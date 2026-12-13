package inframq

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ob "GCFeed/internal/domain/outbox"
	config "GCFeed/internal/infra/config"
	amqp "github.com/rabbitmq/amqp091-go"
)

func TestConfirmAndReturn(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		ack, returned, closed bool
		tag                   uint64
		success               bool
	}{
		{"routed", true, false, false, 1, true},
		{"return_and_ack_both_ready", true, true, false, 1, false},
		{"return_and_nack", false, true, false, 1, false},
		{"nack", false, false, false, 1, false},
		{"wrong_tag", true, false, false, 2, false},
		{"closed", false, false, true, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			confirms := make(chan amqp.Confirmation, 1)
			returns := make(chan amqp.Return, 1)
			closed := make(chan *amqp.Error, 1)
			if tc.returned {
				returns <- amqp.Return{ReplyCode: 312}
			}
			if tc.closed {
				close(closed)
			} else {
				confirms <- amqp.Confirmation{DeliveryTag: tc.tag, Ack: tc.ack}
			}
			err := awaitConfirmation(t.Context(), 1, confirms, returns, closed)
			if (err == nil) != tc.success || errors.Is(err, ErrUnroutable) != tc.returned {
				t.Fatalf("confirmation: %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := awaitConfirmation(ctx, 1, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// A real AMQP handshake is proxied over loopback. Pause reading at the proxy,
// so the client exhausts the TCP send buffer before it can await a confirm.
func proxyPublisher(t *testing.T, stallWrite bool) (*VideoPublisher, string) {
	t.Helper()
	addr := os.Getenv("GCFEED_TEST_AMQP_URL")
	if addr == "" {
		t.Skip("requires isolated broker")
	}
	u, err := url.Parse(addr)
	if err != nil {
		t.Fatal(err)
	}
	backend := u.Host
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	u.Host = listener.Addr().String()
	var pause atomic.Bool
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		front, err := listener.Accept()
		if err != nil {
			return
		}
		defer front.Close()
		back, err := net.DialTimeout("tcp", backend, time.Second)
		if err != nil {
			return
		}
		defer back.Close()
		if !stallWrite {
			front, back = back, front
		}
		go io.Copy(front, back)
		buf := make([]byte, 4096)
		for {
			n, err := front.Read(buf)
			if err != nil {
				return
			}
			if pause.Load() {
				<-stop
				return
			}
			if _, err = back.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	cfg := config.DefaultOutbox()
	if stallWrite {
		cfg.WriteTimeout = 150 * time.Millisecond
	} else {
		cfg.ConfirmTimeout = 250 * time.Millisecond
	}
	p := NewVideoPublisher(config.RabbitMQConfig{URL: u.String()}, cfg)
	t.Cleanup(p.Close)
	if err := p.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	pause.Store(true)
	return p, addr
}

func TestVideoPublisherWriteDeadline(t *testing.T) {
	p, _ := proxyPublisher(t, true)
	if err := p.socket.(*net.TCPConn).SetWriteBuffer(4096); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 4<<20)
	start := time.Now()
	err := p.Publish(t.Context(), ob.Delivery{Target: ob.Fanout, Payload: payload})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "publish write") || elapsed >= p.cfg.ConfirmTimeout || p.ch != nil {
		t.Fatalf("write result %v after %v", err, elapsed)
	}
	t.Logf("socket write interrupted after %v (confirm timeout %v)", elapsed, p.cfg.ConfirmTimeout)
}

// Hold the broker's reply while leaving the client-to-broker path untouched.
func TestVideoPublisherLostConfirm(t *testing.T) {
	p, addr := proxyPublisher(t, false)
	conn, err := amqp.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.mq.VideoPublishedQueue = q.Name
	j := ob.Delivery{EventID: "confirm-lost", Target: ob.Fanout, Payload: []byte("{}")}
	if err = p.Publish(t.Context(), j); !errors.Is(err, context.DeadlineExceeded) || p.ch != nil {
		t.Fatalf("confirm result: %v", err)
	}
	p.mq.URL = addr
	if err = p.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = p.Publish(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		d, ok, err := ch.Get(q.Name, true)
		if err != nil || !ok || d.MessageId != j.EventID {
			t.Fatalf("lost accepted delivery: %v", err)
		}
	}
}
