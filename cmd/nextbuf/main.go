package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"nextbuf/internal/database"
	"nextbuf/internal/forum/badges"
	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/forum/web"
	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/pay"
	"nextbuf/internal/themes"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		slog.Error("nextbuf", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	const usage = "usage: nextbuf [serve|migrate|seed|theme pack <directory> <file.zip>]"
	if len(args) > 0 && args[0] == "theme" {
		if len(args) != 4 || args[1] != "pack" {
			return errors.New(usage)
		}
		archive, err := themes.PackDirectory(args[2])
		if err != nil {
			return err
		}
		return os.WriteFile(args[3], archive, 0644)
	}
	command := "serve"
	if len(args) == 1 {
		command = args[0]
	}
	if len(args) > 1 || (command != "serve" && command != "migrate" && command != "seed") {
		return errors.New(usage)
	}

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL to a PostgreSQL connection string")
	}
	connectCtx, cancelConnect := context.WithTimeout(ctx, 10*time.Second)
	defer cancelConnect()
	pool, err := pgxpool.New(connectCtx, dsn)
	if err != nil {
		return errors.New("could not parse DATABASE_URL")
	}
	defer pool.Close()
	if err := pool.Ping(connectCtx); err != nil {
		return fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	cancelConnect()

	if command == "seed" {
		return database.SeedDemo(ctx, pool)
	}
	if err := database.Migrate(ctx, pool); err != nil {
		return err
	}
	if command == "migrate" {
		return nil
	}
	addr := os.Getenv("NEXTBUF_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8223"
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	var cache *redis.Client
	if redisAddr := os.Getenv("NEXTBUF_REDIS_ADDR"); redisAddr != "" {
		cache = redis.NewClient(&redis.Options{
			Addr:                  redisAddr,
			Password:              os.Getenv("NEXTBUF_REDIS_PASSWORD"),
			DialTimeout:           50 * time.Millisecond,
			MaxRetries:            -1,
			DialerRetries:         1,
			ContextTimeoutEnabled: true,
		})
		defer cache.Close()
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           web.NewRealtimeHandler(serveCtx, pool, cache),
		BaseContext:       func(net.Listener) context.Context { return serveCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	stopped := make(chan error, 1)
	reviewCtx, stopReview := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() {
		trust.Review(reviewCtx, pool)
	})
	workers.Go(func() {
		badges.Review(reviewCtx, pool)
	})
	workers.Go(func() {
		media.RunCleanup(reviewCtx, pool)
	})
	workers.Go(func() {
		web.RunPostEnhancementDraws(reviewCtx, pool)
	})
	workers.Go(func() {
		web.RunScheduledTopics(reviewCtx, pool)
	})
	workers.Go(func() {
		web.RunAIAgents(reviewCtx, pool)
	})
	workers.Go(func() {
		web.RunMemberNotificationMail(reviewCtx, pool)
	})
	workers.Go(func() {
		pay.RunNotifications(reviewCtx, pool)
	})
	workers.Go(func() {
		oauth.RunCleanup(reviewCtx, pool)
	})
	defer func() {
		stopReview()
		workers.Wait()
	}()
	slog.Info("NextBuf listening", "addr", listener.Addr().String())
	go func() {
		stopped <- server.Serve(listener)
	}()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}
