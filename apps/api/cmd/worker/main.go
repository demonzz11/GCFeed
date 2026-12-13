package main

import (
	applicationoutbox "GCFeed/internal/application/outbox"
	appsemantic "GCFeed/internal/application/semantic"
	infraoutbox "GCFeed/internal/infra/persistence/outbox"
	indexstore "GCFeed/internal/infra/persistence/semantic"
	infravideo "GCFeed/internal/infra/persistence/video"
	provider "GCFeed/internal/infra/semantic"
	"context"
	"database/sql"
	"flag"
	"log"
	"os/signal"
	"syscall"
	"time"

	applicationembedding "GCFeed/internal/application/embedding"
	applicationinteraction "GCFeed/internal/application/interaction"
	applicationvideo "GCFeed/internal/application/video"
	infracache "GCFeed/internal/infra/cache"
	infraconfig "GCFeed/internal/infra/config"
	infradatabase "GCFeed/internal/infra/database"
	inframetrics "GCFeed/internal/infra/metrics"
	inframq "GCFeed/internal/infra/mq"
	infraembedding "GCFeed/internal/infra/persistence/embedding"
	infrafeed "GCFeed/internal/infra/persistence/feed"
	infrainteraction "GCFeed/internal/infra/persistence/interaction"
	migration "GCFeed/internal/infra/persistence/migration"

	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

const configPath = "./configs/config.yaml"

func main() {
	replay := flag.Uint64("replay-outbox", 0, "reset one DEAD delivery by id and exit")
	flag.Parse()
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "replay-outbox" && *replay == 0 {
			log.Fatal("replay-outbox requires a positive id")
		}
	})
	cfg, err := infraconfig.LoadConfig(configPath)
	if err != nil {
		log.Fatalf("load config failed: %v", err)
	}
	if *replay == 0 && cfg.RabbitMQ.URL == "" {
		log.Fatal("rabbitmq url is required for worker")
	}
	if *replay == 0 && cfg.Redis.Addr == "" {
		log.Fatal("redis addr is required for worker")
	}

	sqlDB, err := infradatabase.New(cfg.Database)
	if err != nil {
		log.Fatalf("init database failed: %v", err)
	}
	defer closeSQL(sqlDB)

	gormDB, err := gorm.Open(gormmysql.New(gormmysql.Config{Conn: sqlDB}), &gorm.Config{})
	if err != nil {
		log.Fatalf("init gorm failed: %v", err)
	}
	repo := infraoutbox.New(gormDB)
	if *replay != 0 {
		if err := repo.Replay(context.Background(), *replay); err != nil {
			log.Fatal(err)
		}
		log.Printf("outbox id=%d queued for replay", *replay)
		return
	}
	if err := migration.AutoMigrate(gormDB); err != nil {
		log.Fatalf("auto migrate failed: %v", err)
	}

	relay, err := applicationoutbox.New(repo, cfg.Outbox, func() applicationoutbox.Publisher {
		return inframq.NewVideoPublisher(cfg.RabbitMQ, cfg.Outbox)
	})
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := inframetrics.RunServer(ctx, ":9091"); err != nil {
			log.Printf("metrics server failed: %v", err)
		}
	}()

	jobs := indexstore.New(gormDB, cfg.Semantic.Space())
	if cfg.Semantic.Indexing {
		embedder, err := provider.New(cfg.Semantic, indexstore.Ledger{DB: gormDB})
		if err != nil {
			log.Printf("semantic executor disabled: %v", err)
		} else {
			executor := appsemantic.Executor{Jobs: jobs, Provider: embedder, Config: cfg.Semantic}
			stopped := make(chan struct{})
			go func() { defer close(stopped); executor.Run(ctx) }()
			defer func() { stop(); <-stopped }()
		}
	}
	redisClient := infracache.NewRedisClient(cfg.Redis)
	defer redisClient.Close()
	cache := infracache.NewFeedCache(redisClient)
	done := make(chan struct{})
	// On a fresh broker, declare the durable queues before the first claim.
	started := false
	for ctx.Err() == nil {
		rabbitMQ, err := inframq.NewRabbitMQ(cfg.RabbitMQ)
		if err == nil {
			if !started {
				started = true
				go func() { defer close(done); relay.Run(ctx) }()
			}
			session, cancel := context.WithCancel(ctx)
			closed := rabbitMQ.ConsumerClosed()
			err = startWorkers(session, gormDB, rabbitMQ, cache, jobs)
			if err == nil {
				log.Println("gcfeed worker is running")
				select {
				case <-ctx.Done():
				case reason := <-closed:
					log.Printf("consumer channel closed: %v", reason)
				}
			}
			cancel()
			closeRabbitMQ(rabbitMQ)
		}
		if err != nil {
			log.Printf("worker connection: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(cfg.Outbox.RetryBase):
		}
	}
	if started {
		<-done
	}
	log.Println("gcfeed worker stopped")
}

func startWorkers(ctx context.Context, gormDB *gorm.DB, rabbitMQ *inframq.RabbitMQ, feedCache *infracache.FeedCache, jobs applicationembedding.TaskWriter) error {
	interactionRepo := infrainteraction.New(gormDB)
	actionWorker := applicationinteraction.NewActionWorker(interactionRepo, rabbitMQ)
	if err := actionWorker.Start(ctx); err != nil {
		return err
	}

	feedRepo := infrafeed.New(gormDB)
	feedPreheater := applicationvideo.NewFeedPreheater(feedRepo, feedCache)
	videos := infravideo.New(gormDB)
	fanoutWorker := applicationvideo.NewFanoutWorker(feedRepo, nil, feedCache, feedPreheater)
	if err := rabbitMQ.ConsumeVideoPublished(ctx, applicationvideo.PublishedOnly(videos, fanoutWorker.HandleVideoPublished)); err != nil {
		return err
	}

	embeddingRepo := infraembedding.New(gormDB)
	embeddingService := applicationembedding.New(embeddingRepo, nil)
	embeddingWorker := applicationembedding.NewVideoEmbeddingWorker(embeddingService, nil).WithTasks(jobs)
	return rabbitMQ.ConsumeVideoPublishedForEmbedding(ctx, applicationvideo.PublishedOnly(videos, embeddingWorker.HandleVideoPublished))
}

func closeSQL(db *sql.DB) {
	if db != nil {
		_ = db.Close()
	}
}

func closeRabbitMQ(rabbitMQ *inframq.RabbitMQ) {
	if rabbitMQ != nil {
		_ = rabbitMQ.Close()
	}
}
