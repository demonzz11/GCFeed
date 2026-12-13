package infrasearch

import (
	emb "GCFeed/internal/domain/embedding"
	domainsearch "GCFeed/internal/domain/search"
	video "GCFeed/internal/domain/video"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// Default InnoDB stopwords include a, i and two-letter words such as
// be, by, of. Map one character of each and the language punctuation
// to searchable digits. This is only a recall key. Check original text
// after MATCH to reject collisions (e.g. AI vs 01) and partial tokens.
var replacements = []string{"a", "0", "i", "1", "e", "3", "o", "4", "y", "5", "+", "6", "#", "7"}
var encode = strings.NewReplacer(replacements...)

func EnsureIndex(db *gorm.DB) error {
	var size int
	if err := db.Raw("SELECT @@ngram_token_size").Row().Scan(&size); err != nil {
		return err
	}
	if size != 2 {
		return fmt.Errorf("search requires ngram_token_size=2, found %d", size)
	}
	var ddl string
	inspect := func() error {
		var name string
		return db.Raw("SHOW CREATE TABLE video").Row().Scan(&name, &ddl)
	}
	if err := inspect(); err != nil {
		return err
	}
	if !strings.Contains(ddl, "`ft_search_v1`") {
		expr := "LOWER(CONCAT_WS(' ',title,description))"
		for i := 0; i < len(replacements); i += 2 {
			expr = fmt.Sprintf("REPLACE(%s,'%s','%s')", expr, replacements[i], replacements[i+1])
		}
		err := db.Exec("ALTER TABLE video ADD COLUMN search_text_v1 TEXT GENERATED ALWAYS AS (" + expr + ") STORED, ADD FULLTEXT INDEX ft_search_v1(search_text_v1) WITH PARSER ngram").Error
		var me *mysql.MySQLError
		// API and worker may both migrate at startup.
		if err != nil && (!errors.As(err, &me) || (me.Number != 1060 && me.Number != 1061)) {
			return err
		}
		if err := inspect(); err != nil {
			return err
		}
	}
	for _, line := range strings.Split(ddl, "\n") {
		if strings.Contains(line, "FULLTEXT KEY `ft_search_v1` (`search_text_v1`)") && strings.Contains(line, "WITH PARSER `ngram`") {
			return nil
		}
	}
	return errors.New("video.ft_search_v1 must use FULLTEXT with ngram parser")
}

type Repository struct{ db *gorm.DB }

func New(db *gorm.DB) *Repository { return &Repository{db} }

func (r *Repository) Retrieve(ctx context.Context, q domainsearch.Query, limit int) ([]domainsearch.Hit, error) {
	var hits []domainsearch.Hit
	statement, args := Statement(q, limit)
	if q.WithHash {
		var rows []struct {
			domainsearch.Hit
			Title, Description string
		}
		if err := r.db.WithContext(ctx).Raw(statement, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			row.TextHash = emb.TextHash(emb.BuildVideoText(row.Title, row.Description))
			hits = append(hits, row.Hit)
		}
		return hits, nil
	}
	err := r.db.WithContext(ctx).Raw(statement, args...).Scan(&hits).Error
	return hits, err
}

// Statement is shared with the EXPLAIN ANALYZE integration harness.
func Statement(q domainsearch.Query, limit int) (string, []any) {
	var phrases, filters []string
	var params []any
	const original = "LOWER(CONCAT_WS(' ',title,description))"
	for _, term := range q.Terms {
		if term == "golang" {
			term = "go"
		}
		phrases = append(phrases, `+"`+encode.Replace(term)+`"`)
		if term[0] < 128 {
			pattern := regexp.QuoteMeta(term)
			if term == "go" {
				pattern = "go(lang)?"
			}
			filters = append(filters, "REGEXP_LIKE("+original+", ?)")
			params = append(params, "(^|[^a-z0-9])"+pattern+"([^a-z0-9]|$)")
		} else {
			filters = append(filters, "LOCATE(?, "+original+") > 0")
			params = append(params, term)
		}
	}
	against := strings.Join(phrases, " ")
	const match = "MATCH(search_text_v1) AGAINST (? IN BOOLEAN MODE)"
	projection := "SELECT id AS video_id, "
	if q.WithHash {
		projection += "title,description, "
	}
	sql := projection + match + " AS score FROM video WHERE " + match +
		" AND status = ? AND published_at IS NOT NULL AND " + strings.Join(filters, " AND ") +
		" ORDER BY score DESC, published_at DESC, id DESC LIMIT ?"
	args := append([]any{against, against, video.StatusPublished}, params...)
	return sql, append(args, limit)
}
