// Package deepseek implements the native Chat Completions streaming protocol.
package deepseek

import (
	a "GCFeed/internal/domain/assistant"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const endpoint = "https://api.deepseek.com/chat/completions"
const maxOutput = 1200

type Client struct {
	key, model string
	http       *http.Client
	quota      a.Quota
}

func New(model string, quota a.Quota, transport http.RoundTripper) *Client {
	if model == "" {
		model = "deepseek-flash"
	}
	return &Client{key: strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")), model: model, quota: quota, http: &http.Client{
		Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (c *Client) Ready() bool {
	return c.key != "" && (c.model == "deepseek-flash" || c.model == "deepseek-v4-pro")
}

var tools = json.RawMessage(`[
 {"type":"function","function":{"name":"search_videos","description":"搜索站内已发布视频。将自然语言提炼为短关键词，例如 Redis 缓存、Go 并发。多个词必须同时命中，去除语气词。","parameters":{"type":"object","properties":{"q":{"type":"string","minLength":2,"maxLength":64}},"required":["q"],"additionalProperties":false}}},
 {"type":"function","function":{"name":"get_video","description":"查询用户指定或已返回的视频详情，仅含标题与描述。禁止猜测 ID。","parameters":{"type":"object","properties":{"video_id":{"type":"integer","minimum":1}},"required":["video_id"],"additionalProperties":false}}}
]`)

func (c *Client) Stream(ctx context.Context, messages []a.Message, allowTools bool, emit func(string) error) ([]a.Call, int, error) {
	if !c.Ready() {
		return nil, 0, a.Unavailable
	}
	data := map[string]any{"model": c.model, "messages": messages, "max_tokens": maxOutput, "stream": true,
		"stream_options": map[string]bool{"include_usage": true}, "thinking": map[string]string{"type": "disabled"}}
	if allowTools {
		data["tools"] = tools
	}
	body, err := json.Marshal(data)
	if err != nil || len(body) > 64000 {
		return nil, 0, a.Invalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, a.Unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "text/event-stream")
	// Conservative local estimate. Keep the entire reservation on unknown usage.
	settle, err := c.quota.Reserve(ctx, len(body)+maxOutput+512)
	if err != nil {
		return nil, 0, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, a.Unavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 429 {
		return nil, 0, a.Limited
	}
	if res.StatusCode != 200 {
		return nil, 0, a.Unavailable
	}
	calls, tokens, err := decode(res.Body, allowTools, emit)
	if err != nil && ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	if err == nil {
		settle(tokens)
	}
	return calls, tokens, err
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
			Calls   []struct {
				Index    int        `json:"index"`
				ID       string     `json:"id"`
				Type     string     `json:"type"`
				Function a.Function `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Finish string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		Total int `json:"total_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func decode(r io.Reader, allowTools bool, emit func(string) error) ([]a.Call, int, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, 2<<20))
	var calls []a.Call
	var finish string
	var tokens, size int
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			if finish == "stop" && len(calls) == 0 && size > 0 {
				return nil, tokens, nil
			}
			if finish == "tool_calls" && len(calls) > 0 {
				seen := map[string]bool{}
				for _, c := range calls {
					if c.ID == "" || len(c.ID) > 128 || seen[c.ID] || c.Type != "function" || c.Function.Name == "" {
						return nil, 0, a.Invalid
					}
					seen[c.ID] = true
				}
				return calls, tokens, nil
			}
			break
		}
		var part chunk
		if json.Unmarshal([]byte(payload), &part) != nil || len(part.Error) > 0 || len(part.Choices) > 1 {
			return nil, 0, a.Unavailable
		}
		if part.Usage.Total > 0 {
			tokens = part.Usage.Total
		}
		if len(part.Choices) == 0 {
			continue
		}
		if finish != "" {
			return nil, 0, a.Unavailable
		}
		choice := part.Choices[0]
		finish = choice.Finish
		for _, fragment := range choice.Delta.Calls {
			i := fragment.Index
			if !allowTools || i < 0 || i > len(calls) || i >= 3 {
				return nil, 0, a.Invalid
			}
			if i == len(calls) {
				calls = append(calls, a.Call{})
			}
			call := &calls[i]
			call.ID += fragment.ID
			call.Type += fragment.Type
			call.Function.Name += fragment.Function.Name
			call.Function.Arguments += fragment.Function.Arguments
			if len(call.Function.Arguments) > 1024 || len(call.Function.Name) > 64 || len(call.ID) > 128 || len(call.Type) > 12 {
				return nil, 0, a.Invalid
			}
		}
		text := choice.Delta.Content
		if text != "" && len(calls) == 0 {
			size += len(text)
			if size > 16384 {
				return nil, 0, a.Unavailable
			}
			if err := emit(text); err != nil {
				return nil, 0, err
			}
		}
	}
	// Network EOF, length limit, safety rejection and incomplete tool streams
	// are not completed turns.
	return nil, 0, a.Unavailable
}
