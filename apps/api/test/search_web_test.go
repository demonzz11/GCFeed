package test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSearchBrowser(t *testing.T) {
	dir := os.Getenv("GCFEED_SEARCH_WEB")
	if dir == "" {
		t.Skip("run scripts/test-search.sh for Firefox and disposable media")
	}
	client := followingRedis(t)
	db := followingMySQL(t)
	g := searchRouter(t, db, client.Options().Addr)
	seedLessons(t, db)
	// Force a second page without changing the evaluation corpus.
	requireFollowingOK(t, db.Exec("UPDATE video SET description=CONCAT(description,' 分页') WHERE id<=13").Error)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "Redis" {
			time.Sleep(800 * time.Millisecond)
		}
		g.ServeHTTP(w, r)
	})
	mux.Handle("/uploads/", http.FileServer(http.Dir(dir)))
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	server := httptest.NewServer(mux)
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join(dir, "search-web.mjs"), server.URL)
	output, err := cmd.CombinedOutput()
	t.Log(string(output))
	requireFollowingOK(t, err)
}
