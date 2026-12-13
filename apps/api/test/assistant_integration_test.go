package test

import (
	app "GCFeed/internal/application/assistant"
	search "GCFeed/internal/application/search"
	a "GCFeed/internal/domain/assistant"
	cache "GCFeed/internal/infra/cache"
	deepseek "GCFeed/internal/infra/deepseek"
	jwt "GCFeed/internal/infra/jwt"
	store "GCFeed/internal/infra/persistence/assistant"
	feed "GCFeed/internal/infra/persistence/feed"
	kw "GCFeed/internal/infra/persistence/search"
	handler "GCFeed/internal/interfaces/http/assistant"
	auth "GCFeed/internal/interfaces/http/middleware"

	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Redirect only this test client's model traffic to a loopback protocol fixture.
type fixtureTransport struct{ target *url.URL }

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.deepseek.com" || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-only" {
		return nil, fmt.Errorf("invalid model request")
	}
	req := r.Clone(r.Context())
	req.URL.Host = f.target.Host
	req.URL.Scheme = f.target.Scheme
	return http.DefaultTransport.RoundTrip(req)
}

type assistantLab struct {
	db           *gorm.DB
	server       *httptest.Server
	owner, other string
	requests     atomic.Int32
	cancelled    chan struct{}
}

func (l *assistantLab) fixture(w http.ResponseWriter, r *http.Request) {
	l.requests.Add(1)
	var body struct {
		Messages []a.Message
		Stream   bool
		Model    string
		Tools    []json.RawMessage
		Thinking struct{ Type string }
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !body.Stream || body.Model != "deepseek-flash" || body.Thinking.Type != "disabled" || len(body.Messages) < 2 {
		w.WriteHeader(400)
		return
	}
	last := body.Messages[len(body.Messages)-1]
	w.Header().Set("Content-Type", "text/event-stream")
	delta := func(s string) {
		b, _ := json.Marshal(map[string]string{"content": s})
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", b)
		w.(http.Flusher).Flush()
	}
	finish := func(reason string) {
		fmt.Fprintf(w, "data: {\"choices\":[{\"finish_reason\":%q,\"delta\":{}}],\"usage\":{\"total_tokens\":63}}\n\ndata: [DONE]\n\n", reason)
	}
	call := func(name, args string) {
		// Split a JSON argument across SSE frames.
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":%q,"arguments":"{"}}]}}]}`+"\n\n", name)
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`+"\n\n", args)
		finish("tool_calls")
	}
	if last.Role == "tool" {
		if last.ToolID != "call_1" || len(body.Tools) != 0 || body.Messages[len(body.Messages)-2].Role != "assistant" {
			return
		}
		if strings.Contains(last.Content, "Go 并发入门") {
			delta("根据标题和描述，这条视频介绍了如何用 WaitGroup 等待任务结束。[1]")
			finish("stop")
			return
		}
		if !strings.Contains(last.Content, "Redis 缓存穿透") || !strings.Contains(last.Content, "Redis 缓存雪崩") {
			return
		}
		delta("站内找到了 **3 条** 相关视频。根据标题和描述，建议先从这两个场景入手。\n\n")
		time.Sleep(180 * time.Millisecond)
		delta("1. **缓存穿透** [1]　同一个不存在的商品被反复查询，可以短暂缓存空值，减少数据库访问。\n")
		time.Sleep(170 * time.Millisecond)
		delta("2. **缓存雪崩** [3]　大量缓存同时过期时，给过期时间加一点随机偏移，让请求分散到达。\n\n")
		delta("最后再看 **缓存一致性** [2]，想一想数据库更新后为什么仍可能读到旧值。")
		finish("stop")
		return
	}
	var in struct {
		Question string
		VideoID  int64 `json:"selected_video_id"`
	}
	if json.Unmarshal([]byte(last.Content), &in) != nil || len(body.Tools) != 2 {
		return
	}
	switch {
	case in.Question == "等待停止":
		delta("这段回答尚未完成。")
		select {
		case <-r.Context().Done():
			select {
			case l.cancelled <- struct{}{}:
			default:
			}
		case <-time.After(8 * time.Second):
		}
		return
	case in.Question == "错误工具":
		call("execute_sql", `"sql":"SELECT 1"}`)
		return
	case in.Question == "错误参数":
		call("search_videos", `"q":"Go","owner":1}`)
		return
	case in.Question == "视频 1":
		call("get_video", `"video_id":1}`)
		return
	case in.Question == "无结果":
		call("search_videos", `"q":"不存在的课程"}`)
		return
	case in.Question == "伪造引用":
		delta("我看过这条视频 [99]。")
	case in.Question == "中断":
		delta("未完成。")
		return
	case in.Question == "限流":
		w.WriteHeader(429)
		return
	case in.Question == "接着说" || strings.Contains(in.Question, "示例"):
		if len(body.Messages) < 4 || body.Messages[len(body.Messages)-2].Role != "assistant" {
			return
		}
		delta("可以用下面的 Go 代码给过期时间增加随机偏移：\n\n\u0060\u0060\u0060go\nttl := time.Hour + time.Duration(rand.IntN(60))*time.Second\n\u0060\u0060\u0060\n")
	case in.VideoID != 0:
		if !strings.Contains(last.Content, "Go 并发入门") {
			return
		}
		delta("根据标题和描述，这条视频介绍如何启动 goroutine 并等待所有任务完成。[1]")
	case strings.Contains(in.Question, "Redis"):
		call("search_videos", `"q":"Redis 缓存"}`)
		return
	default:
		delta("你好。")
	}
	finish("stop")
}

func newLab(t *testing.T, real bool) *assistantLab {
	t.Helper()
	db := followingMySQL(t)
	red := followingRedis(t)
	seedLessons(t, db)
	lab := &assistantLab{db: db, cancelled: make(chan struct{}, 1)}
	quota := cache.AssistantQuota{Client: red, PerMinute: 100, DailyCalls: 100, DailyTokens: 2000000}
	var transport http.RoundTripper
	if !real {
		t.Setenv("DEEPSEEK_API_KEY", "test-only")
		fake := httptest.NewServer(http.HandlerFunc(lab.fixture))
		t.Cleanup(fake.Close)
		target, _ := url.Parse(fake.URL)
		transport = fixtureTransport{target}
	} else {
		quota.DailyCalls = 4
		quota.DailyTokens = 80000
	}
	repo := feed.New(db)
	svc := app.New(store.Store{DB: db}, search.New(kw.New(db), repo, cache.NewSearchSnapshots(red), "test-only"), repo, deepseek.New("deepseek-flash", quota, transport), quota, 2, 55*time.Second)
	manager, err := jwt.NewManager("search-test-secret", "")
	requireFollowingOK(t, err)
	lab.owner = signTestToken(t, manager, 701)
	lab.other = signTestToken(t, manager, 702)
	gin.SetMode(gin.TestMode)
	g := gin.New()
	handler.Register(g.Group("/api"), auth.NewJWTAuth(manager), svc)
	mux := http.NewServeMux()
	mux.Handle("/api/assistant/", g)
	mux.Handle("/api/", searchRouter(t, db, red.Options().Addr))
	if dir := os.Getenv("GCFEED_ASSISTANT_WEB"); dir != "" {
		mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
		mux.Handle("/uploads/", http.FileServer(http.Dir(dir)))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	}
	lab.server = httptest.NewServer(mux)
	t.Cleanup(lab.server.Close)
	return lab
}

func (l *assistantLab) request(t *testing.T, method, path, token string, body any, want int) *http.Response {
	t.Helper()
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(t.Context(), method, l.server.URL+"/api/assistant/"+path, bytes.NewReader(data))
	requireFollowingOK(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := l.server.Client().Do(req)
	requireFollowingOK(t, err)
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != want {
		t.Fatalf("%s: %d, expected %d", path, res.StatusCode, want)
	}
	return res
}

func (l *assistantLab) ask(t *testing.T, in app.Input) (a.Thread, string) {
	t.Helper()
	res := l.request(t, "POST", "chat", l.owner, in, 200)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("not SSE")
	}
	var thread a.Thread
	var event, delta string
	scan := bufio.NewScanner(res.Body)
	scan.Buffer(make([]byte, 4096), 1<<20)
	for scan.Scan() {
		line := scan.Text()
		if strings.HasPrefix(line, "event: ") {
			event = line[7:]
			continue
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		b := []byte(line[6:])
		switch event {
		case "error":
			return thread, string(b)
		case "reset":
			delta = ""
		case "delta":
			var s string
			requireFollowingOK(t, json.Unmarshal(b, &s))
			delta += s
		case "done":
			requireFollowingOK(t, json.Unmarshal(b, &thread))
			if len(thread.Turns) == 0 || strings.TrimSpace(delta) != thread.Turns[len(thread.Turns)-1].Answer {
				t.Fatal("SSE content mismatch")
			}
			return thread, ""
		}
	}
	t.Fatal("missing terminal frame")
	return thread, ""
}

func TestAssistantAPI(t *testing.T) {
	l := newLab(t, false)
	l.request(t, "POST", "chat", "", app.Input{Question: "Redis"}, 401)
	l.request(t, "POST", "chat", l.owner, map[string]any{"user_id": 1}, 400)
	l.request(t, "POST", "chat", l.owner, app.Input{Question: "问题", VideoID: 999}, 404)
	thread, msg := l.ask(t, app.Input{Question: "Redis"})
	if msg != "" || len(thread.Turns[0].Cards) != 3 || thread.Turns[0].Tokens != 126 || l.requests.Load() != 2 {
		t.Fatal(thread, msg)
	}
	path := "threads/" + thread.ID
	l.request(t, "GET", path, l.other, nil, 404)
	l.request(t, "DELETE", path, l.other, nil, 404)
	l.request(t, "POST", "chat", l.other, app.Input{ID: thread.ID, Question: "测试", Revision: 1}, 404)
	next, msg := l.ask(t, app.Input{ID: thread.ID, Revision: 1, Question: "接着说"})
	if msg != "" || len(next.Turns) != 2 || !strings.Contains(next.Turns[1].Answer, "rand.IntN") {
		t.Fatal(next, msg)
	}
	l.request(t, "POST", "chat", l.owner, app.Input{ID: thread.ID, Revision: 1, Question: "接着说"}, 409)
	retry, msg := l.ask(t, app.Input{ID: thread.ID, Revision: 2, Regenerate: true})
	if msg != "" || len(retry.Turns) != 2 || retry.Revision != 3 {
		t.Fatal(retry, msg)
	}
	for _, bad := range []string{"错误工具", "错误参数", "伪造引用", "中断", "限流"} {
		if _, failure := l.ask(t, app.Input{Question: bad}); failure == "" {
			t.Fatal(bad)
		}
	}
	empty, msg := l.ask(t, app.Input{Question: "无结果"})
	if msg != "" || len(empty.Turns[0].Cards) > 0 {
		t.Fatal(msg)
	}
	detail, msg := l.ask(t, app.Input{Question: "视频 1"})
	if msg != "" || detail.Turns[0].Cards[0].ID != 1 {
		t.Fatal(msg)
	}
	requireFollowingOK(t, l.db.Exec("UPDATE video SET status=4 WHERE id=15").Error)
	var saved a.Thread
	requireFollowingOK(t, json.NewDecoder(l.request(t, "GET", path, l.owner, nil, 200).Body).Decode(&saved))
	if len(saved.Turns[0].Cards) > 0 || !strings.Contains(saved.Turns[0].Answer, "已隐藏") {
		t.Fatal(saved)
	}
	l.request(t, "DELETE", path, l.owner, nil, 204)
	l.request(t, "GET", path, l.owner, nil, 404)
	res := l.request(t, "POST", "chat", l.owner, app.Input{Question: "等待停止"}, 200)
	scan := bufio.NewScanner(res.Body)
	for scan.Scan() && scan.Text() != "event: delta" {
	}
	res.Body.Close()
	select {
	case <-l.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request not cancelled")
	}
}

func TestAssistantBrowser(t *testing.T) {
	dir := os.Getenv("GCFEED_ASSISTANT_WEB")
	if dir == "" {
		t.Skip("run scripts/test-assistant.sh")
	}
	l := newLab(t, false)
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join(dir, "assistant-web.mjs"), l.server.URL)
	cmd.Env = append(os.Environ(), "TEST_TOKEN="+l.owner)
	b, err := cmd.CombinedOutput()
	t.Log(string(b))
	requireFollowingOK(t, err)
}

func TestAssistantLive(t *testing.T) {
	if os.Getenv("GCFEED_DEEPSEEK_SMOKE") != "authorized" || os.Getenv("DEEPSEEK_API_KEY") == "" {
		t.Skip("requires explicit DeepSeek smoke opt-in and key")
	}
	l := newLab(t, true)
	first, msg := l.ask(t, app.Input{Question: "请用站内搜索找 Redis 缓存相关视频，推荐两条，说明各自的主题。"})
	if msg != "" || len(first.Turns[0].Cards) == 0 {
		t.Fatal("no verified search result", msg)
	}
	next, msg := l.ask(t, app.Input{ID: first.ID, Revision: first.Revision, Question: "接着上一个问题，仅根据第一个结果的简介，给一个学习建议。"})
	if msg != "" || len(next.Turns) != 2 {
		t.Fatal("follow-up", msg)
	}
	for _, turn := range next.Turns {
		t.Logf("ids=%v tokens=%d answer=%s", turn.IDs, turn.Tokens, turn.Answer)
	}
}

func TestAssistantQuota(t *testing.T) {
	r := followingRedis(t)
	q := cache.AssistantQuota{Client: r, PerMinute: 1, DailyCalls: 10, DailyTokens: 200}
	ctx := t.Context()
	uid := time.Now().UnixNano()
	if q.Admit(ctx, uid) != nil || q.Admit(ctx, uid) != a.Limited {
		t.Fatal("user rate")
	}
	// Respect prior reservations in this disposable instance on repeated runs.
	key := "ai:budget:" + time.Now().UTC().Format("20060102")
	for field, limit := range map[string]*int{"tokens": &q.DailyTokens, "calls": &q.DailyCalls} {
		n, err := r.HGet(ctx, key, field).Int()
		if err != nil && err != redis.Nil {
			t.Fatal(err)
		}
		*limit += n
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			_, err := q.Reserve(ctx, 100)
			if err == nil {
				accepted.Add(1)
			} else if err != a.Limited {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 2 {
		t.Fatal(accepted.Load())
	}
}

func TestAssistantDisabled(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	db := followingMySQL(t)
	seedLessons(t, db)
	g := searchRouter(t, db, followingRedis(t).Options().Addr)
	manager, err := jwt.NewManager("search-test-secret", "")
	requireFollowingOK(t, err)
	token := signTestToken(t, manager, 701)
	req := httptest.NewRequest("POST", "/api/assistant/chat", strings.NewReader(`{"question":"查找 Redis"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	requireStatus(t, w, 503)
	p, _ := getSearch(t, g, "Redis", "", token, 10, 200, nil)
	if len(p.Items) != 4 {
		t.Fatal(p)
	}
}
