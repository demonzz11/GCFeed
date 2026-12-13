package assistant

import (
	"context"
	"errors"
	"time"
)

var (
	Invalid     = errors.New("请检查问题、会话版本或工具参数")
	Missing     = errors.New("会话或视频不存在，或已不可见")
	Conflict    = errors.New("对话已变化，请重新打开")
	Unavailable = errors.New("AI 服务暂不可用，请稍后重试")
	Limited     = errors.New("请求过于频繁或已达到 AI 预算，请稍后再试")
	Unsafe      = errors.New("无法核实回答中的视频引用，请换一种问法")
)

type Card struct {
	ID     int64  `json:"video_id"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Cover  string `json:"cover_url"`
}
type Turn struct {
	Question string  `json:"question"`
	Answer   string  `json:"answer"`
	IDs      []int64 `json:"source_ids,omitempty"`
	Cards    []Card  `json:"cards,omitempty"`
	Tokens   int     `json:"tokens"`
}
type Thread struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	VideoID  int64     `json:"video_id,omitempty"`
	Revision int       `json:"revision"`
	Updated  time.Time `json:"updated_at"`
	Turns    []Turn    `json:"turns,omitempty"`
}
type Store interface {
	List(context.Context, int64) ([]Thread, error)
	Get(context.Context, int64, string) (Thread, error)
	Save(context.Context, int64, *Thread) error
	Delete(context.Context, int64, string) error
}
type Function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
type Call struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function Function `json:"function"`
}
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Calls   []Call `json:"tool_calls,omitempty"`
	ToolID  string `json:"tool_call_id,omitempty"`
}
type Model interface {
	Ready() bool
	Stream(context.Context, []Message, bool, func(string) error) ([]Call, int, error)
}
type Quota interface {
	Admit(context.Context, int64) error
	Reserve(context.Context, int) (func(int), error)
}
