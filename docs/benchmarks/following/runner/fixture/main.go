package main

import (
	"GCFeed/internal/infra/persistence/migration"
	"fmt"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"os"
	"strconv"
	"strings"
	"time"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func arg(i int) int { x, e := strconv.Atoi(os.Args[i]); must(e); return x }
func main() {
	n, noise, authors := arg(1), arg(2), arg(3)
	if n < 20000 || n > 1000000 || noise < 0 || noise > 1000000 || authors < 900 || authors > 10000 {
		panic("fixture size")
	}
	db, e := gorm.Open(mysql.Open(os.Getenv("MY")))
	must(e)
	exec := func(q string, a ...any) { must(db.Exec(q, a...).Error) }
	start := time.Now()
	// Fail if the isolated schema already exists. Never truncate data.
	name := fmt.Sprintf("fixture_%d", n)
	exec("CREATE DATABASE " + name)
	db, e = gorm.Open(mysql.Open(strings.Replace(os.Getenv("MY"), "/bench?", "/"+name+"?", 1)))
	must(e)
	must(migration.AutoMigrate(db))
	exec("CREATE TABLE seq(n INT PRIMARY KEY)")
	exec("INSERT INTO seq VALUES(0)")
	for m := 1; m < max(n, noise, 360000); m *= 2 {
		exec("INSERT INTO seq SELECT n+? FROM seq", m)
	}
	exec("INSERT INTO account(id,account,password,nickname,role) SELECT n+1,CONCAT('u',n+1),'x',CONCAT('author-',n+1),'user' FROM seq WHERE n<?", authors)
	exec("INSERT INTO user_follow(user_id,target_user_id,status) SELECT 2000000+FLOOR(n/36),1+MOD(n,36),1 FROM seq WHERE n<360000")
	exec("INSERT INTO user_follow(user_id,target_user_id,status) SELECT 3000000+FLOOR(n/24),37+MOD(n,?-36),1 FROM seq WHERE n<?", authors, noise)
	// Ordinary, wide, multi-outbox, sparse, hot, deep, overflow and stale.
	for i, p := range [][2]int{{40, 0}, {800, 0}, {40, 12}, {2, 0}, {5, 1}, {800, 0}, {40, 36}, {40, 0}} {
		exec("INSERT INTO user_follow(user_id,target_user_id,status) SELECT ?,n+51,1 FROM seq WHERE n<?", 1000001+i, p[0])
		if p[1] > 0 {
			exec("INSERT INTO user_follow(user_id,target_user_id,status) SELECT ?,n+1,1 FROM seq WHERE n<?", 1000001+i, p[1])
		}
	}
	exec("INSERT INTO user_follow(user_id,target_user_id,status) VALUES(1000008,41,2)")
	exec("INSERT INTO user_relation_stat(user_id,following_count,follower_count) SELECT target_user_id,0,COUNT(*) FROM user_follow WHERE status=1 GROUP BY target_user_id")
	for i := 0; i < n; i += 20000 {
		exec(`INSERT INTO video(id,author_id,title,description,media_url,cover_url,status,published_at)
 SELECT n+1,CASE WHEN n%10=0 THEN 1 WHEN n%20=1 THEN 41 ELSE 1+MOD(CRC32(CAST(n AS CHAR)),?) END,
 CONCAT('clip-',n),REPEAT('d',64),CONCAT('/v/',n,'.mp4'),CONCAT('/c/',n,'.jpg'),2,
 TIMESTAMPADD(MICROSECOND,(FLOOR(n/30)*10+9-FLOOR(MOD(n,30)/3))*100000,'2026-01-01 00:00:00') FROM seq WHERE n>=? AND n<?`, authors, i, min(i+20000, n))
	}
	exec("INSERT INTO video_stat(video_id,like_count,comment_count,favorite_count) SELECT id,id%71,id%7,id%11 FROM video")
	exec("INSERT INTO interaction_action(user_id,video_id,action_type,status) SELECT 1000001+MOD(n,8),n+1,'like',1 FROM seq WHERE n<? AND MOD(n,17)=0", n)
	exec("ANALYZE TABLE video,user_follow,user_relation_stat,interaction_action")
	var facts []map[string]any
	for _, q := range []string{"SELECT count(*) AS videos,sum(author_id=1) AS hot,sum(author_id=41) AS stale FROM video", "SELECT count(*) AS edges FROM user_follow", "SELECT column_type FROM information_schema.columns WHERE table_schema=database() AND table_name='video' AND column_name='published_at'", "SELECT @@innodb_buffer_pool_size AS pool,@@version AS version,@@time_zone AS tz", "SHOW INDEX FROM video"} {
		facts = nil
		must(db.Raw(q).Scan(&facts).Error)
		fmt.Println(q, facts)
	}
	fmt.Println("seed", n, noise, authors, time.Since(start))
}
