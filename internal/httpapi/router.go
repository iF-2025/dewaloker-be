package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"github.com/iF-2025/dewaloker-be/internal/market"
	"github.com/iF-2025/dewaloker-be/internal/vacancy"
	"gorm.io/gorm"
)

type AIChecker interface{ Check(context.Context) error }
type Dependencies struct {
	DB          *gorm.DB
	AI          AIChecker
	Logger      *slog.Logger
	Extractor   vacancy.Extractor
	Marketplace market.Model
}
type ServiceStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

func New(cfg config.Config, deps Dependencies) *gin.Engine {
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	router.Use(func(c *gin.Context) {
		start := time.Now()
		var id [16]byte
		_, _ = rand.Read(id[:])
		requestID := hex.EncodeToString(id[:])
		c.Set("request_id", requestID)
		c.Header("X-Request-ID", requestID)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Cache-Control", "no-store")
		c.Next()
		log.Info("request", "request_id", requestID, "method", c.Request.Method, "path", c.Request.URL.Path, "status", c.Writer.Status(), "duration_ms", time.Since(start).Milliseconds())
	})
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, recovered any) {
		log.Error("panic recovered", "request_id", c.GetString("request_id"), "method", c.Request.Method, "path", c.Request.URL.Path, "panic", recovered)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{"code": "internal_error", "message": "Terjadi kesalahan pada server."},
		})
	}))
	router.Use(cors.New(cors.Config{AllowOrigins: cfg.CORSOrigins, AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, AllowHeaders: []string{"Origin", "Content-Type", "Authorization", "X-Idempotency-Key"}, AllowCredentials: true, ExposeHeaders: []string{"X-Request-ID"}, MaxAge: 12 * time.Hour}))
	router.GET("/health/live", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"service": "dewaloker-be", "status": "ok"}) })
	router.GET("/health/ready", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if !databaseReady(ctx, deps.DB) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"service": "dewaloker-be", "status": "not_ready", "database": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"service": "dewaloker-be", "status": "ok", "database": "ok"})
	})
	api := router.Group("/api/v1")
	api.GET("/meta", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"service": "dewaloker-be", "version": "0.1.0", "environment": cfg.Environment})
	})
	api.GET("/status", func(c *gin.Context) {
		statuses := []ServiceStatus{{Name: "backend", Status: "ok"}, {Name: "database", Status: "unavailable"}, {Name: "ai", Status: "unavailable"}}
		var dbOK, aiOK bool
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			dbCtx, cancelDB := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancelDB()
			dbOK = databaseReady(dbCtx, deps.DB)
		}()
		go func() {
			defer wg.Done()
			aiCtx, cancelAI := context.WithTimeout(c.Request.Context(), cfg.AITimeout)
			defer cancelAI()
			aiOK = deps.AI != nil && deps.AI.Check(aiCtx) == nil
		}()
		wg.Wait()
		if dbOK {
			statuses[1].Status = "ok"
		}
		if aiOK {
			statuses[2].Status = "ok"
		}
		c.JSON(http.StatusOK, gin.H{"services": statuses})
	})
	router.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "not_found", "message": "Route not found"}})
	})
	market.Register(api, deps.DB, deps.Marketplace, cfg.CORSOrigins, cfg.Environment == "production", log)
	vacancy.Register(api, deps.DB, deps.Extractor, vacancy.Credentials{
		Username: cfg.AdminUser, PasswordHash: cfg.AdminHash,
		SecureCookie: cfg.Environment == "production", Suggestions: cfg.Suggestions, Origins: cfg.CORSOrigins, Logger: log,
	})
	return router
}

func databaseReady(ctx context.Context, db *gorm.DB) bool {
	if db == nil {
		return false
	}
	connection, err := db.DB()
	return err == nil && connection.PingContext(ctx) == nil
}
