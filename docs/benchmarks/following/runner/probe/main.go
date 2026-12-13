package main

import (
	app "GCFeed/internal/application/feed"
	feed "GCFeed/internal/domain/feed"
	cache "GCFeed/internal/infra/cache"
	cfg "GCFeed/internal/infra/config"
	repo "GCFeed/internal/infra/persistence/feed"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"net"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var ctx = context.Background()
var db *gorm.DB
var pool *sql.DB
var client *redis.Client
var fc *cache.FeedCache
var svc *app.Service
var names = []string{"ordinary", "wide", "multi", "sparse", "hot", "deep", "overflow", "stale"}
var profiles = make(map[string][]sample)
var variant, mode string
var size, clients, round, n, limit int

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func num(s string) int { n, e := strconv.Atoi(s); must(e); return n }
func output(x any)     { must(json.NewEncoder(os.Stdout).Encode(x)) }

type cardStatsOnly struct{ app.FeedCache }
type sample struct {
	Name     string
	Offset   int
	Req      app.FeedRequest
	Expected [32]byte
	First    int64
	Count    int
}
type traceKey struct{}
type obs struct {
	SQL, Window, Full, Overflow, Pull, SQLus, Pullus, Pageus, Batches, Commands, RedisUs, IndexUs, RedisErrors int
	Capture                                                                                                    bool
	Text                                                                                                       []string
}
type sqlLog struct{ logger.Interface }

func (s sqlLog) Trace(c context.Context, start time.Time, fc func() (string, int64), err error) {
	o, _ := c.Value(traceKey{}).(*obs)
	if o == nil {
		return
	}
	q, rows := fc()
	us := int(time.Since(start).Microseconds())
	o.SQL++
	o.SQLus += us
	if strings.Contains(q, "user_relation_stat") {
		o.Pull++
		o.Pullus += us
		if rows > 32 {
			o.Overflow++
		}
	}
	if strings.Contains(q, "JOIN user_follow AS f") {
		o.Pageus += us
		if strings.Contains(q, "v.id >=") {
			o.Window++
		} else {
			o.Full++
		}
	}
	if o.Capture {
		o.Text = append(o.Text, q)
	}
}

var rx, tx, dials atomic.Int64

type wire struct{ net.Conn }

func (w wire) Read(b []byte) (int, error)  { n, e := w.Conn.Read(b); rx.Add(int64(n)); return n, e }
func (w wire) Write(b []byte) (int, error) { n, e := w.Conn.Write(b); tx.Add(int64(n)); return n, e }

type hook struct{}

func (h hook) DialHook(next redis.DialHook) redis.DialHook {
	return func(c context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		w, e := next(c, network, addr)
		if e != nil {
			return nil, e
		}
		return wire{w}, nil
	}
}
func record(c context.Context, t time.Time, k int, index bool, e error) error {
	if o, _ := c.Value(traceKey{}).(*obs); o != nil {
		us := int(time.Since(t).Microseconds())
		o.RedisUs += us
		o.Batches++
		o.Commands += k
		if index {
			o.IndexUs += us
		}
		if e != nil {
			o.RedisErrors++
		}
	}
	return e
}
func (h hook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(c context.Context, m redis.Cmder) error {
		t := time.Now()
		e := next(c, m)
		return record(c, t, 1, false, e)
	}
}
func (h hook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(c context.Context, m []redis.Cmder) error {
		t := time.Now()
		e := next(c, m)
		return record(c, t, len(m), len(m) > 0 && (m[0].Name() == "exists" || m[0].Name() == "zcard"), e)
	}
}

type serverMetric struct{ Calls, Us int64 }

func server() map[string]serverMetric {
	m := map[string]serverMetric{}
	if mode == "down" {
		return m
	}
	s, e := client.Info(ctx, "commandstats").Result()
	must(e)
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, "cmdstat_") {
			continue
		}
		a := strings.SplitN(l[8:], ":", 2)
		switch a[0] {
		case "mget", "zcard", "zrevrangebyscore", "zrevrangebylex", "exists", "set", "hgetall", "get", "zrange":
			var v serverMetric
			fmt.Sscanf(a[1], "calls=%d,usec=%d,", &v.Calls, &v.Us)
			m[a[0]] = v
		}
	}
	return m
}
func viewer(i int) int64 { return 1000001 + int64(i) }
func indexSeed() {
	var rows []*feed.FeedPageItem
	must(db.Raw("SELECT id video_id,author_id,published_at FROM video ORDER BY published_at DESC,id DESC").Scan(&rows).Error)
	var cnt [8]int
	var big [37]int
	small := []int64{40, 800, 40, 2, 5, 800, 40, 40}
	for _, item := range rows {
		a := item.AuthorID
		if a <= 36 {
			if big[a] < 501 {
				must(fc.AddAuthorOutboxItem(ctx, a, item, 500))
				big[a]++
			}
			continue
		}
		var users []int64
		for j, s := range small {
			if cnt[j] < 1001 && ((a >= 51 && a < 51+s) || (j == 7 && a == 41)) {
				users = append(users, viewer(j))
				cnt[j]++
			}
		}
		if len(users) > 0 {
			must(fc.AddInboxItems(ctx, a, users, item, 1000))
		}
	}
	output(map[string]any{"N": size, "version": variant, "inboxWrites": cnt, "outboxWrites": big})
}
func damage() {
	for _, version := range []string{"v1", "v2"} {
		key := func(typ string, id int64) string {
			s := fmt.Sprint(id)
			if version == "v2" {
				s = "{" + s + "}"
			}
			return "feed:following:" + typ + ":" + version + ":" + s
		}
		for j := range names {
			k := key("inbox", viewer(j))
			if j == 0 || j == 5 {
				must(client.Del(ctx, k).Err())
			} else {
				must(client.ZRemRangeByRank(ctx, k, -2, -2).Err())
			}
		}
		for a := int64(1); a <= 36; a += 2 {
			must(client.Del(ctx, key("author", a)).Err())
		}
	}
}
func digest(p *app.FeedResult) [32]byte { b, e := json.Marshal(p); must(e); return sha256.Sum256(b) }
func prepare() {
	plain := app.New(repo.New(db))
	for i, name := range names {
		var list []feed.FeedPageItem
		must(db.Raw("SELECT v.id AS video_id,v.published_at FROM video v JOIN user_follow f ON v.author_id=f.target_user_id WHERE f.user_id=? AND f.status=1 AND v.status=2 AND v.published_at IS NOT NULL ORDER BY v.published_at DESC,v.id DESC LIMIT 2500", viewer(i)).Scan(&list).Error)
		for j := range 4 {
			off := j * limit
			if name == "deep" {
				off += 1200
			}
			if name == "sparse" && len(list) < 4*limit {
				off = j * len(list) / 4
			}
			req := app.FeedRequest{ViewerID: viewer(i), Limit: limit, Scene: feed.SceneFollowing}
			if off > 0 {
				r := list[off-1]
				b, e := json.Marshal(struct {
					Time string `json:"published_at"`
					ID   int64  `json:"video_id"`
				}{r.PublishedAt.UTC().Format(time.RFC3339Nano), r.VideoID})
				must(e)
				req.Cursor = base64.RawURLEncoding.EncodeToString(b)
			}
			p, e := plain.GetFeed(ctx, req)
			must(e)
			if len(p.Items) != min(len(list)-off, limit) || p.HasMore != (len(list) > off+limit) {
				panic("oracle page size")
			}
			for k, item := range p.Items {
				if item.VideoID != list[off+k].VideoID {
					panic("oracle order")
				}
			}
			s := sample{name, off, req, digest(p), p.Items[0].VideoID, len(p.Items)}
			profiles[name] = append(profiles[name], s)
		}
	}
	for j := range 4 {
		for _, name := range names {
			profiles["mixed"] = append(profiles["mixed"], profiles[name][j])
		}
	}
}
func plans() {
	for _, s := range profiles["mixed"] {
		o := &obs{Capture: true}
		p, e := svc.GetFeed(context.WithValue(ctx, traceKey{}, o), s.Req)
		must(e)
		if variant != "A" && digest(p) != s.Expected {
			panic("incorrect")
		}
		for _, q := range o.Text {
			if !strings.Contains(q, "JOIN user_follow AS f") && !strings.Contains(q, "user_relation_stat") {
				continue
			}
			kind := "full"
			if strings.Contains(q, "v.id >=") {
				kind = "window"
			} else if strings.Contains(q, "user_relation_stat") {
				kind = "pull"
			}
			c, e := pool.Conn(ctx)
			must(e)
			r, e := c.QueryContext(ctx, "/*bench_probe*/ "+q)
			must(e)
			for r.Next() {
			}
			must(r.Err())
			must(r.Close())
			var examined, sorted, scan, passes, ps int
			must(c.QueryRowContext(ctx, `SELECT ROWS_EXAMINED,SORT_ROWS,SORT_SCAN,SORT_MERGE_PASSES,TIMER_WAIT FROM performance_schema.events_statements_history WHERE THREAD_ID=PS_CURRENT_THREAD_ID() AND SQL_TEXT LIKE '/*bench_probe*/%' ORDER BY EVENT_ID DESC LIMIT 1`).Scan(&examined, &sorted, &scan, &passes, &ps))
			var plan string
			must(c.QueryRowContext(ctx, "EXPLAIN ANALYZE "+q).Scan(&plan))
			must(c.Close())
			output(map[string]any{"Version": variant, "Mode": mode, "Size": size, "Name": s.Name, "Offset": s.Offset, "Kind": kind, "SQL": q, "Plan": plan, "Examined": examined, "Sorted": sorted, "SortScan": scan, "MergePasses": passes, "SQLus": ps / 1000000})
		}
	}
}
func cg(path string) int64 {
	b, e := os.ReadFile(path)
	if e != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) > 1 {
		f = f[1:]
	}
	v, _ := strconv.ParseInt(f[0], 10, 64)
	return v
}

var mc, rc = os.Getenv("MC"), os.Getenv("RC")

func cpu() int64 {
	var r syscall.Rusage
	must(syscall.Getrusage(syscall.RUSAGE_SELF, &r))
	return (r.Utime.Nano() + r.Stime.Nano()) / 1000
}

type peaks struct {
	Samples, MaxInUse, SumInUse, GoMax int
	RSS, MyMem, RdMem                  int64
}

func (p *peaks) sample() {
	x := pool.Stats().InUse
	p.Samples++
	p.SumInUse += x
	p.MaxInUse = max(x, p.MaxInUse)
	p.GoMax = max(runtime.NumGoroutine(), p.GoMax)
	b, _ := os.ReadFile("/proc/self/statm")
	p.RSS = max(p.RSS, int64(num(strings.Fields(string(b))[1])*os.Getpagesize()))
	p.MyMem = max(p.MyMem, cg(mc+"/memory.current"))
	p.RdMem = max(p.RdMem, cg(rc+"/memory.current"))
}

type result struct {
	Size, Clients, N, Round                                      int
	Version, Mode, Name                                          string
	Elapsed, CPU, MyCPU, RdCPU, WaitCount, WaitUs, Rx, Tx, Dials int64
	RPS, GoodRPS                                                 float64
	P50, P95, P99, Errors, Wrong, Retry                          int
	peaks
	obs
	Server map[string]serverMetric
	Detail [][5]int
}

func one(s sample) (*obs, int, int) {
	o := new(obs)
	t := time.Now()
	p, e := svc.GetFeed(context.WithValue(ctx, traceKey{}, o), s.Req)
	dt := int(time.Since(t).Microseconds())
	if e != nil {
		return o, dt, 1
	}
	if digest(p) != s.Expected {
		return o, dt, 2
	}
	return o, dt, 0
}
func measure(name string) {
	jobs := profiles[name]
	if mode != "down" {
		// Refresh the normal 15s statistics TTL ahead of each timed batch.
		// This keeps the candidate-index comparison independent of previous batches.
		for _, s := range jobs {
			one(s)
		}
		var cursor uint64
		for {
			keys, next, e := client.Scan(ctx, cursor, "video:stat:v1:*", 1000).Result()
			must(e)
			if len(keys) > 0 {
				pipe := client.Pipeline()
				for _, k := range keys {
					pipe.Expire(ctx, k, 15*time.Second)
				}
				_, e = pipe.Exec(ctx)
				must(e)
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
		var warm sync.WaitGroup
		for i := range clients {
			warm.Add(1)
			go func() { defer warm.Done(); one(jobs[i%len(jobs)]) }()
		}
		warm.Wait()
	}
	a := result{Size: size, Clients: clients, Version: variant, Mode: mode, N: n, Name: name, Round: round, Detail: make([][5]int, n)}
	timings := make([]int, n)
	logs := make([]*obs, n)
	var wg sync.WaitGroup
	var next atomic.Int64
	ready := make(chan struct{})
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				o, dt, st := one(jobs[i%len(jobs)])
				logs[i] = o
				timings[i] = dt
				a.Detail[i] = [5]int{dt, st, o.SQL, o.Commands, o.RedisUs}
			}
		}()
	}
	sh := server()
	rx.Store(0)
	tx.Store(0)
	dials.Store(0)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			a.sample()
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	b := pool.Stats()
	cm, cr := cg(mc+"/cpu.stat"), cg(rc+"/cpu.stat")
	cp := cpu()
	t := time.Now()
	close(ready)
	wg.Wait()
	a.Elapsed = time.Since(t).Microseconds()
	a.CPU = cpu() - cp
	a.MyCPU = cg(mc+"/cpu.stat") - cm
	a.RdCPU = cg(rc+"/cpu.stat") - cr
	close(stop)
	<-done
	end := pool.Stats()
	a.WaitCount = end.WaitCount - b.WaitCount
	a.WaitUs = (end.WaitDuration - b.WaitDuration).Microseconds()
	a.Rx = rx.Load()
	a.Tx = tx.Load()
	a.Dials = dials.Load()
	a.Server = server()
	for k, v := range a.Server {
		v.Calls -= sh[k].Calls
		v.Us -= sh[k].Us
		if v.Calls == 0 {
			delete(a.Server, k)
		} else {
			a.Server[k] = v
		}
	}
	for i, o := range logs {
		if a.Detail[i][1] == 1 {
			a.Errors++
		}
		if a.Detail[i][1] == 2 {
			a.Wrong++
		}
		a.SQL += o.SQL
		a.SQLus += o.SQLus
		a.Pull += o.Pull
		a.Pullus += o.Pullus
		a.Pageus += o.Pageus
		a.Overflow += o.Overflow
		a.Window += o.Window
		a.Full += o.Full
		if o.Window > 0 && o.Full > 0 {
			a.Retry++
		}
		a.Commands += o.Commands
		a.Batches += o.Batches
		a.RedisUs += o.RedisUs
		a.IndexUs += o.IndexUs
		a.RedisErrors += o.RedisErrors
	}
	sort.Ints(timings)
	q := func(p int) int { return timings[(n*p+99)/100-1] }
	a.P50 = q(50)
	a.P95 = q(95)
	a.P99 = q(99)
	a.RPS = float64(n) * 1e6 / float64(a.Elapsed)
	a.GoodRPS = float64(n-a.Wrong-a.Errors) * 1e6 / float64(a.Elapsed)
	output(a)
}
func main() {
	variant = os.Args[1]
	size = num(os.Args[2])
	mode = os.Args[3]
	limit = 20
	var e error
	db, e = gorm.Open(mysql.Open(strings.Replace(os.Getenv("MY"), "/bench?", fmt.Sprintf("/fixture_%d?", size), 1)), &gorm.Config{Logger: sqlLog{logger.Default}})
	must(e)
	pool, e = db.DB()
	must(e)
	defer pool.Close()
	pool.SetMaxOpenConns(50)
	pool.SetMaxIdleConns(10)
	client = cache.NewRedisClient(cfg.RedisConfig{Addr: os.Getenv("RD"), DB: num(os.Getenv("DATA_DB"))})
	defer client.Close()
	client.AddHook(hook{})
	fc = cache.NewFeedCache(client)
	var adapter app.FeedCache = fc
	if variant == "C" {
		adapter = cardStatsOnly{fc}
	}
	svc = app.New(repo.New(db), app.WithFeedCache(adapter))
	switch mode {
	case "index":
		indexSeed()
		return
	case "damage":
		damage()
		return
	}
	prepare()
	if mode == "check" {
		for _, s := range profiles["mixed"] {
			p, e := svc.GetFeed(ctx, s.Req)
			must(e)
			ids := []int64{}
			for _, x := range p.Items {
				ids = append(ids, x.VideoID)
			}
			output(map[string]any{"Version": variant, "Size": size, "Name": s.Name, "Offset": s.Offset, "OK": digest(p) == s.Expected, "FirstWant": s.First, "CountWant": s.Count, "IDs": ids, "More": p.HasMore})
		}
		return
	}
	if mode == "manifest" {
		for _, s := range profiles["mixed"] {
			output(s)
		}
		return
	}
	if os.Args[4] == "plans" {
		plans()
		return
	}
	clients = num(os.Args[4])
	n = num(os.Args[5])
	round = num(os.Args[6])
	for _, name := range strings.Split(os.Args[7], ",") {
		if name == "mixed" && mode != "down" && clients == 8 {
			n *= 4
		}
		measure(name)
	}
}
