package interfaceshttpsearch

import (
	applicationsearch "GCFeed/internal/application/search"
	"github.com/gin-gonic/gin"
	"time"
)

type item struct {
	VideoID         int64     `json:"video_id"`
	AuthorID        int64     `json:"author_id"`
	AuthorNickname  string    `json:"author_nickname"`
	AuthorAvatarURL string    `json:"author_avatar_url"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	MediaURL        string    `json:"media_url"`
	CoverURL        string    `json:"cover_url"`
	PublishedAt     time.Time `json:"published_at"`
	LikeCount       int       `json:"like_count"`
	CommentCount    int       `json:"comment_count"`
	FavoriteCount   int       `json:"favorite_count"`
}

func responseFromResult(result applicationsearch.SearchResult) gin.H {
	items := make([]item, 0, len(result.Items))
	for _, card := range result.Items {
		stat := result.Stats[card.VideoID]
		items = append(items, item{
			VideoID: card.VideoID, AuthorID: card.AuthorID,
			AuthorNickname: card.AuthorNickname, AuthorAvatarURL: card.AuthorAvatarURL,
			Title: card.Title, Description: card.Description, PublishedAt: card.PublishedAt,
			MediaURL: card.MediaURL, CoverURL: card.CoverURL,
			LikeCount: stat.LikeCount, CommentCount: stat.CommentCount, FavoriteCount: stat.FavoriteCount,
		})
	}
	return gin.H{
		"requested_mode": result.Requested, "actual_mode": result.Actual, "fallback_reason": result.Fallback,
		"model_version": result.Model, "index_version": result.Index,
		"items": items, "has_more": result.NextCursor != "", "next_cursor": result.NextCursor,
		"truncated": result.Truncated, "paging_unavailable": result.PagingUnavailable,
	}
}
