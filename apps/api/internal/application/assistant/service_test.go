package assistant

import (
	a "GCFeed/internal/domain/assistant"
	"context"
	"strings"
	"testing"
	"time"
)

func TestCitationBoundaries(t *testing.T) {
	for _, s := range []string{"我看完了。", "参考 [2]。", "推荐《虚构内容》。", "视频 ID 99。", "[跳转](/videos/2)\n"} {
		var got string
		b := answer{n: 1, emit: func(_ string, v any) error { got += v.(string); return nil }}
		var err error
		for _, r := range s {
			err = b.push(string(r))
			if err != nil {
				break
			}
		}
		if err != a.Unsafe || got != "" {
			t.Fatal(s, err, got)
		}
	}
	b := answer{n: 1, emit: func(string, any) error { return nil }}
	if err := b.push("只根据简介 [1]。"); err != nil || !strings.Contains(b.text.String(), "[1]") {
		t.Fatal(err)
	}
}

type waitModel struct{ started chan struct{} }

func (waitModel) Ready() bool { return true }
func (m waitModel) Stream(ctx context.Context, _ []a.Message, _ bool, _ func(string) error) ([]a.Call, int, error) {
	close(m.started)
	<-ctx.Done()
	return nil, 0, ctx.Err()
}

type admit struct{ a.Quota }

func (admit) Admit(context.Context, int64) error { return nil }
func TestAssistantDeadlineAndConcurrency(t *testing.T) {
	m := waitModel{make(chan struct{})}
	s := New(nil, nil, nil, m, admit{}, 1, 150*time.Millisecond)
	ask := func() error {
		_, err := s.Ask(t.Context(), 1, Input{Question: "Hi"}, func(string, any) error { return nil })
		return err
	}
	ch := make(chan error, 1)
	go func() { ch <- ask() }()
	<-m.started
	if err := ask(); err != a.Limited {
		t.Fatal(err)
	}
	if err := <-ch; err != context.DeadlineExceeded {
		t.Fatal(err)
	}
}
