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
			return errors.New("database connection failed; check DATABASE_URL and PostgreSQL")
		}
		connection, _ := db.DB()
		defer func() { _ = connection.Close() }()
	} else {
		log.Warn("DATABASE_URL unset: readiness remains unavailable")
	}
	api := httpapi.New(cfg, httpapi.Dependencies{DB: db, AI: aiclient.New(cfg.AIBaseURL, cfg.AITimeout), Logger: log})
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: api, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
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
