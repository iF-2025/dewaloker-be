package market

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/vacancy"
	"gorm.io/gorm"
)

const (
	cookieName = "dewaloker_market_session"
	hrRole     = "hr"
	seekerRole = "seeker"
	sessionAge = 24 * time.Hour
)

type Account struct {
	ID           string    `gorm:"size:26;primaryKey" json:"id"`
	Name         string    `gorm:"size:100;not null" json:"name"`
	Email        string    `gorm:"size:254;uniqueIndex;not null" json:"email"`
	PasswordHash string    `gorm:"size:60;not null" json:"-"`
	Role         string    `gorm:"size:10;not null;check:market_role_valid,role IN ('hr','seeker')" json:"role"`
	CreatedAt    time.Time `json:"-"`
}

func (Account) TableName() string { return "market_accounts" }

type Session struct {
	TokenHash string    `gorm:"size:64;primaryKey"`
	AccountID string    `gorm:"size:26;index;not null"`
	ExpiresAt time.Time `gorm:"index;not null"`
}

func (Session) TableName() string { return "market_sessions" }

type Model interface {
	vacancy.Extractor
	ReviewCV(context.Context, string, []byte) (json.RawMessage, error)
}

type InvalidDocument struct{ Message string }

func (e InvalidDocument) Error() string { return e.Message }

type server struct {
	db        *gorm.DB
	model     Model
	log       *slog.Logger
	secure    bool
	authSlots chan struct{}
	fileSlots chan struct{}
	mu        sync.Mutex
	attempts  map[string]window
}

type window struct {
	reset time.Time
	count int
}

func Migrate(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(426059)").Error; err != nil {
			return err
		}
		return tx.AutoMigrate(&Account{}, &Session{}, &Job{}, &CandidateProfile{}, &Application{},
			&Follow{}, &Thread{}, &Message{})
	})
}

func Register(api *gin.RouterGroup, db *gorm.DB, model Model, origins []string, secure bool, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	h := &server{
		db: db, model: model, log: log, secure: secure, authSlots: make(chan struct{}, 4),
		fileSlots: make(chan struct{}, 4), attempts: make(map[string]window),
	}
	group := api.Group("", func(c *gin.Context) {
		if db == nil {
			fail(c, 503, "service_unavailable", "Layanan sedang tidak tersedia. Coba lagi sebentar.")
			c.Abort()
			return
		}
		method, origin := c.Request.Method, c.GetHeader("Origin")
		unsafe := method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
		if unsafe && ((origin != "" && !slices.Contains(origins, origin)) || c.GetHeader("Sec-Fetch-Site") == "cross-site") {
			fail(c, 403, "invalid_origin", "Buka aplikasi dari alamat resminya.")
			c.Abort()
			return
		}
		c.Next()
	})
	group.GET("/jobs", h.publicJobs)
	group.GET("/jobs/:id", h.publicJob)
	group.POST("/accounts", h.register)
	group.POST("/account/session", h.login)
	private := group.Group("", h.authenticate)
	private.GET("/account/session", func(c *gin.Context) { c.JSON(200, currentAccount(c)) })
	private.DELETE("/account/session", h.logout)
	private.POST("/account/cv-review", h.cvReview)
	private.GET("/people", h.people)
	private.PUT("/people/:id/follow", h.follow)
	private.DELETE("/people/:id/follow", h.unfollow)
	private.POST("/people/:id/thread", h.openThread)
	private.GET("/chat/threads", h.threads)
	private.GET("/chat/threads/:id/messages", h.messages)
	private.POST("/chat/threads/:id/messages", h.sendMessage)
	candidate := private.Group("", func(c *gin.Context) {
		if currentAccount(c).Role != seekerRole {
			fail(c, 403, "seeker_required", "Gunakan akun pencari kerja untuk mengirim lamaran.")
			c.Abort()
			return
		}
		c.Next()
	})
	candidate.GET("/account/candidate-dashboard", h.candidateDashboard)
	candidate.PUT("/account/skills", h.saveSkills)
	candidate.POST("/jobs/:id/applications", h.apply)
	candidate.GET("/jobs/:id/applications/me", h.myApplication)
	hr := private.Group("/hr", func(c *gin.Context) {
		if currentAccount(c).Role != hrRole {
			fail(c, 403, "hr_required", "Gunakan akun HR untuk mengelola lowongan.")
			c.Abort()
			return
		}
		c.Next()
	})
	hr.GET("/jobs", h.ownJobs)
	hr.POST("/jobs", h.createJob)
	hr.PUT("/jobs/:id", h.updateJob)
	hr.POST("/poster", h.readPoster)
	hr.GET("/applications", h.hrApplications)
	hr.PUT("/applications/:id/read", h.readApplication)
}

func fail(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func readJSON(c *gin.Context, target any, max int64) bool {
	if c.ContentType() != "application/json" {
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, max))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && errors.Is(decoder.Decode(new(any)), io.EOF)
}

func (h *server) logger(c *gin.Context) *slog.Logger {
	log := h.log
	if log == nil {
		log = slog.Default()
	}
	if requestID := c.GetString("request_id"); requestID != "" {
		return log.With("request_id", requestID, "method", c.Request.Method, "path", c.Request.URL.Path)
	}
	return log.With("method", c.Request.Method, "path", c.Request.URL.Path)
}

func (h *server) storageError(c *gin.Context, err error) {
	h.logger(c).Error("market storage operation failed", "error", err)
	fail(c, 503, "storage_unavailable", "Penyimpanan belum bisa diakses. Coba lagi sebentar.")
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func newID() string { return rand.Text() }

func validRecordID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for i := range len(id) {
		ch := id[i]
		if !((ch >= 'A' && ch <= 'Z') || (ch >= '2' && ch <= '7')) {
			return false
		}
	}
	return true
}
