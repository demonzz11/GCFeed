package test

import (
	cfg "GCFeed/internal/infra/config"
	router "GCFeed/internal/interfaces/http/router"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func searchRouter(t *testing.T, db *gorm.DB, addr string) *gin.Engine {
	t.Helper()
	sqlDB, err := db.DB()
	requireFollowingOK(t, err)
	conf := &cfg.Config{}
	conf.JWT.Secret = "search-test-secret"
	conf.Internal.Token = "private-test-token"
	conf.Redis.Addr = addr
	conf.Redis.DB = 15
	gin.SetMode(gin.TestMode)
	g := gin.New()
	requireFollowingOK(t, router.Register(g, conf, sqlDB))
	return g
}

func TestSearchInternalBoundary(t *testing.T) {
	db := followingMySQL(t)
	g := searchRouter(t, db, "")
	requireFollowingOK(t, db.Exec("INSERT INTO video(id,author_id,title,status,published_at,media_url,cover_url) VALUES(1,3,'sample',2,NOW(),'a','b')").Error)
	for _, token := range []string{"", "wrong", "private-test-token"} {
		for _, route := range []string{"exposures", "exposure-decisions", "recommendation-candidates"} {
			body := `{"user_id":42,"scene":"recommend","request_id":"check","video_ids":[1],"limit":2}`
			req := httptest.NewRequest(http.MethodPost, "/internal/"+route, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Internal-Token", token)
			w := httptest.NewRecorder()
			g.ServeHTTP(w, req)
			want := 401
			if token == "private-test-token" {
				want = 200
				if route == "exposures" {
					want = 201
				}
			}
			if w.Code != want {
				t.Errorf("%s: want %d, got %d %s", route, want, w.Code, w.Body.String())
			}
		}
		var count int
		requireFollowingOK(t, db.Raw("SELECT COUNT(*) FROM exposures WHERE user_id=42").Row().Scan(&count))
		if (token == "private-test-token") != (count == 1) {
			t.Errorf("unexpected exposure count %d", count)
		}
	}
}
