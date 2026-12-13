package assistant

import (
	app "GCFeed/internal/application/assistant"
	a "GCFeed/internal/domain/assistant"
	auth "GCFeed/internal/interfaces/http/middleware"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

func failure(err error) (int, string) {
	switch {
	case errors.Is(err, a.Invalid), errors.Is(err, a.Unsafe):
		return 400, err.Error()
	case errors.Is(err, a.Conflict):
		return 409, a.Conflict.Error()
	case errors.Is(err, a.Missing):
		return 404, a.Missing.Error()
	case errors.Is(err, a.Limited):
		return 429, a.Limited.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return 504, "生成超时，请重试"
	default:
		return 503, a.Unavailable.Error()
	}
}
func uid(c *gin.Context) int64 { return c.GetInt64(auth.ContextUserIDKey) }
func reply(c *gin.Context, value any, err error) {
	if err != nil {
		code, msg := failure(err)
		c.JSON(code, gin.H{"error": msg})
		return
	}
	c.JSON(200, value)
}
func Register(api *gin.RouterGroup, jwt gin.HandlerFunc, s *app.Service) {
	g := api.Group("/assistant", jwt, func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	g.GET("/threads", func(c *gin.Context) {
		threads, err := s.List(c.Request.Context(), uid(c))
		reply(c, gin.H{"threads": threads, "available": s.Ready()}, err)
	})
	g.GET("/threads/:id", func(c *gin.Context) {
		t, err := s.Get(c.Request.Context(), uid(c), c.Param("id"))
		reply(c, t, err)
	})
	g.DELETE("/threads/:id", func(c *gin.Context) {
		if err := s.Delete(c.Request.Context(), uid(c), c.Param("id")); err != nil {
			reply(c, nil, err)
			return
		}
		c.Status(204)
	})
	g.POST("/chat", func(c *gin.Context) {
		var in app.Input
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			reply(c, nil, a.Invalid)
			return
		}
		emit := func(event string, data any) error {
			if err := c.Request.Context().Err(); err != nil {
				return err
			}
			raw, err := json.Marshal(data)
			if err != nil {
				return err
			}
			if !c.Writer.Written() {
				c.Header("Content-Type", "text/event-stream; charset=utf-8")
				c.Header("X-Accel-Buffering", "no")
				c.Header("Cache-Control", "no-cache, no-store, no-transform")
			}
			_, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, raw)
			c.Writer.Flush()
			return err
		}
		t, err := s.Ask(c.Request.Context(), uid(c), in, emit)
		if err != nil {
			if !c.Writer.Written() {
				reply(c, nil, err)
				return
			}
			_, msg := failure(err)
			_ = emit("error", msg)
			return
		}
		_ = emit("done", t)
	})
}
