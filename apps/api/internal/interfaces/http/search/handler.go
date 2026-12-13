package interfaceshttpsearch

import (
	applicationsearch "GCFeed/internal/application/search"
	domainsearch "GCFeed/internal/domain/search"
	middleware "GCFeed/internal/interfaces/http/middleware"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type Handler struct{ service *applicationsearch.Service }

func New(s *applicationsearch.Service) *Handler { return &Handler{s} }

func owner(c *gin.Context) string {
	if uid := c.GetInt64(middleware.ContextUserIDKey); uid > 0 {
		return "user:" + strconv.FormatInt(uid, 10)
	}
	const cookie = "gcfeed_search"
	id, _ := c.Cookie(cookie)
	if len(id) != 32 || !validHex(id) {
		var nonce [16]byte
		rand.Read(nonce[:])
		id = hex.EncodeToString(nonce[:])
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie(cookie, id, 86400, "/api/search", "", c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https", true)
	}
	return "guest:" + id
}

func validHex(s string) bool { _, err := hex.DecodeString(s); return err == nil }

func (h *Handler) Videos(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if c.GetHeader("Authorization") != "" && c.GetInt64(middleware.ContextUserIDKey) == 0 {
		c.JSON(401, gin.H{"error": "登录状态无效"})
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if err != nil {
		c.JSON(400, gin.H{"error": domainsearch.ErrInvalidLimit.Error()})
		return
	}
	result, err := h.service.SearchMode(c.Request.Context(), c.Query("q"), owner(c), c.Query("cursor"), limit, c.DefaultQuery("mode", "keyword"))
	if err != nil {
		status := 400
		switch {
		case errors.Is(err, domainsearch.ErrExpired):
			status = 410
		case errors.Is(err, domainsearch.ErrUnavailable), errors.Is(err, domainsearch.ErrRecall):
			status = 503
		case errors.Is(err, domainsearch.ErrMode), errors.Is(err, domainsearch.ErrCursor), errors.Is(err, domainsearch.ErrInvalidLimit), errors.Is(err, domainsearch.ErrInvalidQuery):
		default:
			c.JSON(500, gin.H{"error": "搜索失败，请稍后重试"})
			return
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, responseFromResult(result))
}
