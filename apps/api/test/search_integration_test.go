package test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	jwt "GCFeed/internal/infra/jwt"
	infrasearch "GCFeed/internal/infra/persistence/search"
	video "GCFeed/internal/infra/persistence/video"
	"gorm.io/gorm"
)

type searchPage struct {
	Items []struct {
		ID     int64  `json:"video_id"`
		Author string `json:"author_nickname"`
		Likes  int    `json:"like_count"`
	} `json:"items"`
	Cursor    string `json:"next_cursor"`
	More      bool   `json:"has_more"`
	Degraded  bool   `json:"paging_unavailable"`
	Truncated bool
}

func (p searchPage) ids() []int64 {
	var ids []int64
	for _, item := range p.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

func getSearch(t *testing.T, g http.Handler, q, cursor, token string, limit, status int, cookie *http.Cookie) (searchPage, *http.Cookie) {
	t.Helper()
	path := "/api/search/videos?q=" + url.QueryEscape(q) + "&limit=" + strconv.Itoa(limit) + "&cursor=" + url.QueryEscape(cursor)
	req := httptest.NewRequest("GET", path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	requireStatus(t, w, status)
	var p searchPage
	if status == 200 {
		decodeJSON(t, w, &p)
		if p.More != (p.Cursor != "") {
			t.Fatal("cursor/has_more mismatch")
		}
	}
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		cookie = cookies[0]
	}
	return p, cookie
}

func TestSearchSnapshot(t *testing.T) {
	client := followingRedis(t)
	db := followingMySQL(t)
	g := searchRouter(t, db, client.Options().Addr)
	at := time.Now()
	var rows []video.VideoModel
	for id := int64(1); id <= 207; id++ {
		rows = append(rows, video.VideoModel{ID: id, Title: "Redis 缓存", AuthorID: 7, PublishedAt: &at})
	}
	rows[206].Status = 4
	rows[205].Status = 3
	rows[204].Status = 1
	rows[203].PublishedAt = nil
	requireFollowingOK(t, db.Create(&rows).Error)
	requireFollowingOK(t, db.Exec("INSERT INTO account(id,account,password,nickname,role) VALUES(7,'host','','讲师','user')").Error)
	requireFollowingOK(t, db.Exec("INSERT INTO video_stat(video_id,like_count) VALUES(203,7)").Error)
	manager, err := jwt.NewManager("search-test-secret", "")
	requireFollowingOK(t, err)
	user := signTestToken(t, manager, 42)
	other := signTestToken(t, manager, 43)
	first, _ := getSearch(t, g, "Redis", "", user, 10, 200, nil)
	if !first.Truncated || !first.More || len(first.Items) != 10 || first.Items[0].Author != "讲师" || first.Items[0].Likes != 7 {
		t.Fatalf("first: %+v", first)
	}
	ids := first.ids()
	for cursor := first.Cursor; cursor != ""; {
		p, _ := getSearch(t, g, "Redis", cursor, user, 10, 200, nil)
		ids = append(ids, p.ids()...)
		if len(ids) > 200 || len(p.Items) != 10 {
			t.Fatal("snapshot bounds")
		}
		cursor = p.Cursor
	}
	if len(ids) != 200 {
		t.Fatal(len(ids))
	}
	for i, id := range ids {
		if int64(203-i) != id {
			t.Fatalf("order at %d: %v", i, id)
		}
	}
	for _, c := range []string{"bad", first.Cursor[:97] + "z", first.Cursor[:32] + "0b" + first.Cursor[34:]} {
		getSearch(t, g, "Redis", c, user, 10, 400, nil)
	}
	getSearch(t, g, "Redis", first.Cursor, other, 10, 400, nil)
	getSearch(t, g, "缓存", first.Cursor, user, 10, 400, nil)
	getSearch(t, g, "Redis", "", "invalid", 10, 401, nil)
	for _, n := range []int{-1, 0, 51} {
		getSearch(t, g, "Redis", "", user, n, 400, nil)
	}
	getSearch(t, g, strings.Repeat("字", 65), "", user, 1, 400, nil)
	injection, _ := getSearch(t, g, "Redis' UNION SELECT password FROM account --", "", user, 20, 200, nil)
	if len(injection.Items) != 0 {
		t.Fatal("unexpected matches")
	}
	guest, cookie := getSearch(t, g, "Redis", "", "", 2, 200, nil)
	if cookie == nil || !cookie.HttpOnly || !guest.More {
		t.Fatal("missing guest identity")
	}
	getSearch(t, g, "Redis", guest.Cursor, "", 2, 400, nil)
	getSearch(t, g, "Redis", guest.Cursor, "", 2, 200, cookie)
	getSearch(t, g, "Redis", guest.Cursor, user, 2, 400, cookie)
	requireFollowingOK(t, db.Exec("UPDATE video SET status=4 WHERE id BETWEEN 173 AND 193").Error)
	requireFollowingOK(t, db.Exec("UPDATE video SET status=3 WHERE id=172").Error)
	requireFollowingOK(t, db.Create(&video.VideoModel{Title: "Redis", PublishedAt: &at}).Error)
	next, _ := getSearch(t, g, "Redis", first.Cursor, user, 3, 200, nil)
	if !slices.Equal(next.ids(), []int64{171, 170, 169}) {
		t.Fatal(next.ids())
	}
	for _, id := range []int{172, 193} {
		requireStatus(t, performJSONRequest(g, "GET", fmt.Sprintf("/api/videos/%d", id), "", ""), 404)
	}
	key := "search:session:v1:" + first.Cursor[:32]
	ttl, err := client.TTL(t.Context(), key).Result()
	requireFollowingOK(t, err)
	if ttl <= 0 || ttl > 300*time.Second {
		t.Fatal(ttl)
	}
	requireFollowingOK(t, client.Expire(t.Context(), key, 0).Err())
	getSearch(t, g, "Redis", first.Cursor, user, 10, 410, nil)
	// A saturated identity loses only new pagination, not its first page.
	quotaID := time.Now().UnixNano()
	quota := fmt.Sprintf("search:quota:v1:user:%d", quotaID)
	quotaToken := signTestToken(t, manager, quotaID)
	requireFollowingOK(t, client.Set(t.Context(), quota, 32, time.Minute).Err())
	t.Cleanup(func() { client.Del(context.Background(), quota) })
	degraded, _ := getSearch(t, g, "Redis", "", quotaToken, 3, 200, nil)
	if !degraded.Degraded || degraded.More || len(degraded.Items) != 3 {
		t.Fatal(degraded)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	requireFollowingOK(t, err)
	addr := listener.Addr().String()
	listener.Close()
	down := searchRouter(t, db, addr)
	p, _ := getSearch(t, down, "Redis", "", user, 5, 200, nil)
	if !p.Degraded || p.More || len(p.Items) != 5 {
		t.Fatal(p)
	}
	getSearch(t, down, "Redis", first.Cursor, user, 10, 503, nil)
}

const dataDir = "../../../docs/benchmarks/search/"

func searchRows(t *testing.T, name string) [][]string {
	t.Helper()
	data, err := os.ReadFile(dataDir + name + ".tsv")
	requireFollowingOK(t, err)
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		rows = append(rows, strings.Split(line, "\t"))
	}
	return rows
}
func seedLessons(t *testing.T, db *gorm.DB) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var videos []video.VideoModel
	for _, row := range searchRows(t, "videos") {
		id, err := strconv.ParseInt(row[0], 10, 64)
		requireFollowingOK(t, err)
		videos = append(videos, video.VideoModel{ID: id, AuthorID: 7, Title: row[1], Description: row[2], PublishedAt: &at, MediaURL: "/uploads/" + row[0] + ".webm", CoverURL: "/uploads/" + row[0] + ".jpg"})
	}
	requireFollowingOK(t, db.Create(&videos).Error)
	requireFollowingOK(t, db.Exec("INSERT INTO account(id,account,password,nickname,role) VALUES(7,'host','','微课实验室','user')").Error)
}

func TestSearchTerms(t *testing.T) {
	db := followingMySQL(t)
	g := searchRouter(t, db, "")
	seedLessons(t, db)
	at := time.Now()
	requireFollowingOK(t, db.Create(&video.VideoModel{Title: "01 C66 C7", PublishedAt: &at}).Error)
	for q, want := range map[string][]int64{"Go": {1, 2, 3, 12}, "C++": {5, 6}, "C#": {7, 8}, "AI": {9, 10}, "gRPC": {11, 12}, "MVCC": {13}, "redis": {15, 16, 17, 24}, "Go并发": {1, 2}, "gRPC Go": {12}, "召回率": {9}, "分布式事务": {18, 19}, "Kubernetes": nil} {
		p, _ := getSearch(t, g, q, "", "", 20, 200, nil)
		ids := p.ids()
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Errorf("%q got %v want %v", q, ids, want)
		}
	}
}

func TestSearchMigration(t *testing.T) {
	db := followingMySQL(t)
	// Recreate the previous video schema in this disposable database only.
	requireFollowingOK(t, db.Exec("ALTER TABLE video DROP INDEX ft_search_v1, DROP COLUMN search_text_v1").Error)
	seedLessons(t, db)
	requireFollowingOK(t, db.Exec("ALTER TABLE video ADD FULLTEXT INDEX raw_ngram(title,description) WITH PARSER ngram").Error)
	for _, term := range []string{"Go", "C++", "C#", "AI", "gRPC", "MVCC", "Redis"} {
		var before []int64
		requireFollowingOK(t, db.Raw("SELECT id FROM video WHERE MATCH(title,description) AGAINST (? IN NATURAL LANGUAGE MODE) ORDER BY id", term).Scan(&before).Error)
		t.Logf("raw %s: %v", term, before)
	}
	requireFollowingOK(t, db.Exec("ALTER TABLE video DROP INDEX raw_ngram").Error)
	requireFollowingOK(t, infrasearch.EnsureIndex(db))
	g := searchRouter(t, db, "")
	p, _ := getSearch(t, g, "AI", "", "", 10, 200, nil)
	if !slices.Equal(p.ids(), []int64{10, 9}) {
		t.Fatal(p.ids())
	}
	requireFollowingOK(t, db.Exec("UPDATE video SET title='向量检索' WHERE id=10").Error)
	p, _ = getSearch(t, g, "AI", "", "", 10, 200, nil)
	if !slices.Equal(p.ids(), []int64{9}) {
		t.Fatal(p.ids())
	}
}
