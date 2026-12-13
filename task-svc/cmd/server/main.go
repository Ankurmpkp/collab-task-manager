// Command server runs the task service: REST API, WebSocket push and embedded migrations.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/api"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/auth"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/config"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/files"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/realtime"
	"github.com/Ankurmpkp/collab-task-manager/task-svc/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func retry(ctx context.Context, what string, fn func() error) error {
	var err error
	for i := 0; i < 30; i++ {
		if err = fn(); err == nil {
			return nil
		}
		slog.Info("waiting for dependency", "what", what, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return err
}

func run() error {
	cfg := config.Load()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var st *store.Store
	if err := retry(ctx, "postgres", func() (err error) { st, err = store.Open(ctx, cfg.DatabaseURL); return }); err != nil {
		return err
	}
	defer st.Close()
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		return st.Migrate()
	}

	var verifier *auth.Verifier
	if err := retry(ctx, "keycloak jwks", func() (err error) {
		verifier, err = auth.NewJWKSVerifier(ctx, cfg.OIDCJWKSURL, cfg.OIDCIssuer, cfg.OIDCAudience)
		return
	}); err != nil {
		return err
	}

	ropts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return err
	}
	rdb := redis.NewClient(ropts)
	defer rdb.Close()

	var objects *files.S3
	if err := retry(ctx, "object storage", func() (err error) {
		objects, err = files.NewS3(ctx, cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3UseSSL)
		return
	}); err != nil {
		return err
	}

	hub := realtime.NewHub()
	go func() {
		for ctx.Err() == nil {
			if err := hub.Run(ctx, rdb); err != nil {
				slog.Warn("hub stopped, restarting", "err", err)
				time.Sleep(time.Second)
			}
		}
	}()

	gin.SetMode(gin.ReleaseMode)
	srv := &api.Server{
		Store: st, Verifier: verifier, Events: realtime.NewRedisPublisher(rdb, cfg.ReplicaName),
		Hub: hub, Files: objects, Replica: cfg.ReplicaName, MaxUpload: cfg.MaxUpload,
		OriginPatterns: strings.Split(os.Getenv("WS_ORIGINS"), ","),
	}
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	slog.Info("task-svc listening", "addr", cfg.Addr, "replica", cfg.ReplicaName)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
