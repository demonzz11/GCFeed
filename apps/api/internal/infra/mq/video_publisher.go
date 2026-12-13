package inframq

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	ob "GCFeed/internal/domain/outbox"
	config "GCFeed/internal/infra/config"
	amqp "github.com/rabbitmq/amqp091-go"
)

var ErrUnroutable = ob.ErrUnroutable

// VideoPublisher has one outstanding delivery on a dedicated TCP connection.
// A blocked AMQP write can thus be interrupted without affecting any consumer.
type VideoPublisher struct {
	mq       config.RabbitMQConfig
	cfg      config.OutboxConfig
	socket   net.Conn
	ch       *amqp.Channel
	confirms <-chan amqp.Confirmation
	returns  <-chan amqp.Return
	closed   <-chan *amqp.Error
}

func NewVideoPublisher(mq config.RabbitMQConfig, cfg config.OutboxConfig) *VideoPublisher {
	return &VideoPublisher{mq: normalizeRabbitMQConfig(mq), cfg: cfg}
}

func (p *VideoPublisher) Close() {
	if p.socket != nil {
		_ = p.socket.Close()
	}
	p.socket = nil
	p.ch = nil
}

func (p *VideoPublisher) Connect(parent context.Context) error {
	if p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.Close()
	if p.mq.VideoPublishedQueue == p.mq.VideoEmbeddingQueue {
		return errors.New("outbox targets require distinct queues")
	}
	ctx, cancel := context.WithTimeout(parent, p.cfg.ConnectTimeout)
	defer cancel()
	var stop func() bool
	conn, err := amqp.DialConfig(p.mq.URL, amqp.Config{Dial: func(network, addr string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		p.socket = raw
		// Bound AMQP negotiation, Channel.Open and Confirm.Select as well.
		stop = context.AfterFunc(ctx, func() { _ = raw.Close() })
		return raw, nil
	}})
	if err == nil {
		p.ch, err = conn.Channel()
	}
	if err == nil {
		err = p.ch.Confirm(false)
	}
	if stop != nil && !stop() {
		err = ctx.Err()
	}
	if err != nil {
		p.Close()
		return err
	}
	p.returns = p.ch.NotifyReturn(make(chan amqp.Return, 1))
	p.confirms = p.ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	p.closed = p.ch.NotifyClose(make(chan *amqp.Error, 1))
	return nil
}

func (p *VideoPublisher) Publish(ctx context.Context, j ob.Delivery) error {
	var queue string
	switch j.Target {
	case ob.Fanout:
		queue = p.mq.VideoPublishedQueue
	case ob.Embedding:
		queue = p.mq.VideoEmbeddingQueue
	default:
		return fmt.Errorf("unknown video target %q", j.Target)
	}
	if p.ch == nil {
		return amqp.ErrClosed
	}
	tag := p.ch.GetNextPublishSeqNo()
	raw := p.socket
	// amqp091-go v1.10 ignores the context argument to PublishWithContext.
	// Closing the underlying socket also interrupts writes blocked by flow control.
	writeCtx, cancel := context.WithTimeout(ctx, p.cfg.WriteTimeout)
	stop := context.AfterFunc(writeCtx, func() { _ = raw.Close() })
	err := p.ch.Publish("", queue, true, false, amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: j.EventID,
		Type: ob.Published, Timestamp: time.Now(), Body: j.Payload,
	})
	if !stop() {
		err = writeCtx.Err()
	}
	cancel()
	if err != nil {
		p.Close()
		return fmt.Errorf("publish write: %w", err)
	}
	wait, cancelWait := context.WithTimeout(ctx, p.cfg.ConfirmTimeout)
	defer cancelWait()
	err = awaitConfirmation(wait, tag, p.confirms, p.returns, p.closed)
	if err != nil && !errors.Is(err, ErrUnroutable) {
		// No later delivery may consume this channel's late confirm or return.
		p.Close()
	}
	return err
}

func awaitConfirmation(ctx context.Context, tag uint64, confirms <-chan amqp.Confirmation, returns <-chan amqp.Return, closed <-chan *amqp.Error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-closed:
		return amqp.ErrClosed
	case c, ok := <-confirms:
		if !ok {
			return amqp.ErrClosed
		}
		if c.DeliveryTag != tag {
			return fmt.Errorf("unexpected confirm tag %d, want %d", c.DeliveryTag, tag)
		}
		// RabbitMQ sends basic.return BEFORE basic.ack. amqp091-go dispatches it
		// synchronously into our buffered listener before publishing the confirm.
		// Always drain it here, even when both notifications were already ready.
		select {
		case ret, ok := <-returns:
			if !ok {
				return amqp.ErrClosed
			}
			return fmt.Errorf("%w: %d %s", ErrUnroutable, ret.ReplyCode, ret.ReplyText)
		default:
		}
		if !c.Ack {
			return errors.New("broker negative confirmation")
		}
		return nil
	}
}
