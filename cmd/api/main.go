package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/iF-2025/dewaloker-be/internal/aiclient"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"github.com/iF-2025/dewaloker-be/internal/database"
	"github.com/iF-2025/dewaloker-be/internal/httpapi"
	"github.com/iF-2025/dewaloker-be/internal/market"
	"github.com/iF-2025/dewaloker-be/internal/vacancy"
	"github.com/joho/godotenv"
	"gorm.io/gorm"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("server failed", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var db *gorm.DB
	if cfg.DatabaseURL != "" {
		db, err = database.Open(cfg)
		if err != nil {
			log.Error("database connection failed", "error", err)
			return errors.New("database connection failed; check DATABASE_URL and PostgreSQL")
		}
		connection, _ := db.DB()
		defer func() { _ = connection.Close() }()
		migration, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := vacancy.Migrate(migration, db); err != nil {
			log.Error("database migration failed", "schema", "vacancy", "error", err)
			return errors.New("vacancy schema migration failed")
		}
		if err := market.Migrate(migration, db); err != nil {
			log.Error("database migration failed", "schema", "market", "error", err)
			return errors.New("marketplace schema migration failed")
		}
	} else {
		log.Warn("DATABASE_URL unset: readiness remains unavailable")
	}
	ai := aiclient.New(cfg.AIBaseURL, cfg.AITimeout)
	api := httpapi.New(cfg, httpapi.Dependencies{DB: db, AI: ai, Extractor: ai, Marketplace: ai, Logger: log})
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: api, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result := make(chan error, 1)
	go func() { log.Info("server listening", "address", cfg.HTTPAddr); result <- server.ListenAndServe() }()
	select {
	case err := <-result:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
	return nil
}
