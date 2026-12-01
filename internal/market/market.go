package market

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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
	ID           string    `gorm:"size:26;primaryKey" json:"-"`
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
		return tx.AutoMigrate(&Account{}, &Session{}, &Job{})
	})
}

func Register(api *gin.RouterGroup, db *gorm.DB, model Model, origins []string, secure bool) {
	h := &server{
		db: db, model: model, secure: secure, authSlots: make(chan struct{}, 4),
		fileSlots: make(chan struct{}, 4), attempts: make(map[string]window),
	}
	group := api.Group("", func(c *gin.Context) {
		if db == nil {
			fail(c, 503, "Layanan sedang tidak tersedia. Coba lagi sebentar.")
			c.Abort()
			return
		}
		method, origin := c.Request.Method, c.GetHeader("Origin")
		unsafe := method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
		if unsafe && ((origin != "" && !slices.Contains(origins, origin)) || c.GetHeader("Sec-Fetch-Site") == "cross-site") {
			fail(c, 403, "Buka aplikasi dari alamat resminya.")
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
	hr := private.Group("/hr", func(c *gin.Context) {
		if currentAccount(c).Role != hrRole {
			fail(c, 403, "Gunakan akun HR untuk mengelola lowongan.")
			c.Abort()
			return
		}
		c.Next()
	})
	hr.GET("/jobs", h.ownJobs)
	hr.POST("/jobs", h.createJob)
	hr.PUT("/jobs/:id", h.updateJob)
	hr.POST("/poster", h.readPoster)
}

func fail(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": gin.H{"message": message}})
}

func readJSON(c *gin.Context, target any, max int64) bool {
	if c.ContentType() != "application/json" {
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, max))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && errors.Is(decoder.Decode(new(any)), io.EOF)
}

func storageError(c *gin.Context) {
	fail(c, 503, "Penyimpanan belum bisa diakses. Coba lagi sebentar.")
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func newID() string { return rand.Text() }
