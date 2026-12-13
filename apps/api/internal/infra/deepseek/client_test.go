package deepseek

import (
	a "GCFeed/internal/domain/assistant"
	"context"
	"strings"
	"testing"
)

func TestStreamProtocol(t *testing.T) {
	const text = "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"}}]}\n\n"
	const stop = "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
	const done = "data: [DONE]\n\n"
	for _, input := range []string{text, text + stop, text + done, text + strings.Replace(stop, "stop", "length", 1) + done, "data: {}\n\n" + done} {
		if _, _, err := decode(strings.NewReader(input), false, func(string) error { return nil }); err == nil {
			t.Fatal(input)
		}
	}
	input := ": keep-alive\n\n" + text + stop + "data: {\"choices\":[],\"usage\":{\"total_tokens\":72}}\n\n" + done
	var answer string
	_, n, err := decode(strings.NewReader(input), false, func(v string) error { answer += v; return nil })
	if err != nil || n != 72 || answer != "你好" {
		t.Fatal(n, answer, err)
	}
	if _, _, err = decode(strings.NewReader(input), false, func(string) error { return context.Canceled }); err != context.Canceled {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "")
	c := New("", nil, nil)
	if _, _, err = c.Stream(t.Context(), nil, true, nil); err != a.Unavailable || c.model != "deepseek-flash" {
		t.Fatal(err)
	}
}
