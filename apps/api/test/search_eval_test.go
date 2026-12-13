package test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "GCFeed/internal/domain/search"
	infrasearch "GCFeed/internal/infra/persistence/search"
)

// Evaluation runs only against a new disposable database. Labels are used
// outside the API, after capturing the complete ranked response.
func TestSearchBaseline(t *testing.T) {
	db := followingMySQL(t)
	client := followingRedis(t)
	g := searchRouter(t, db, client.Options().Addr)
	seedLessons(t, db)
	server := httptest.NewServer(g)
	defer server.Close()
	var plan, raw strings.Builder
	var version, collation, plugin, table, ddl string
	var size, stop int
	requireFollowingOK(t, db.Raw("SELECT VERSION(), @@ngram_token_size, @@innodb_ft_enable_stopword, @@collation_server, PLUGIN_STATUS FROM information_schema.plugins WHERE plugin_name='ngram'").Row().Scan(&version, &size, &stop, &collation, &plugin))
	requireFollowingOK(t, db.Raw("SHOW CREATE TABLE video").Row().Scan(&table, &ddl))
	fmt.Fprintf(&plan, "MySQL %s ngram_token_size=%d innodb_ft_enable_stopword=%d collation_server=%s ngram=%s\n%s\n", version, size, stop, collation, plugin, ddl)
	if size != 2 || plugin != "ACTIVE" {
		t.Fatal(plan.String())
	}
	for _, text := range []string{"Redis", "Go", "C++", "分布式事务", "Redis 缓存"} {
		q, err := domain.Parse(text)
		requireFollowingOK(t, err)
		sql, args := infrasearch.Statement(q, domain.MaxCandidates+1)
		var explain string
		requireFollowingOK(t, db.Raw("EXPLAIN ANALYZE "+sql, args...).Row().Scan(&explain))
		fmt.Fprintf(&plan, "\n%s\nEXPLAIN ANALYZE %s\nargs=%q\n%s\n", text, sql, fmt.Sprint(args), explain)
		if !strings.Contains(strings.ToLower(explain), "full-text index search") {
			t.Errorf("missing full-text plan: %s", explain)
		}
	}
	raw.WriteString("round\tquery\tus\tids\n")
	queries := searchRows(t, "candidates")
	if len(queries) < 30 {
		t.Fatal("evaluation set too small")
	}
	rounds := 1
	dir := os.Getenv("GCFEED_SEARCH_RESULTS")
	if dir != "" {
		rounds = 10
	}
	for round := 0; round <= rounds; round++ {
		for _, row := range queries {
			path := server.URL + "/api/search/videos?limit=10&q=" + url.QueryEscape(row[0])
			start := time.Now()
			res, err := server.Client().Get(path)
			requireFollowingOK(t, err)
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			elapsed := time.Since(start)
			requireFollowingOK(t, err)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s: %s", row[0], body)
			}
			var p searchPage
			requireFollowingOK(t, json.Unmarshal(body, &p))
			if round > 0 {
				fmt.Fprintf(&raw, "%d\t%s\t%d\t%v\n", round, row[0], elapsed.Microseconds(), p.ids())
			}
		}
	}
	if dir != "" {
		for name, data := range map[string]string{"raw.tsv": raw.String(), "plans.txt": plan.String()} {
			file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
			requireFollowingOK(t, err)
			_, err = file.WriteString(data)
			requireFollowingOK(t, err)
			requireFollowingOK(t, file.Close())
		}
	}
}
