package vacancy

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const sessionCookie = "dewaloker_session"
const sessionDuration = 8 * time.Hour

type access struct {
	db          *gorm.DB
	log         *slog.Logger
	user        string
	hash        []byte
	account     string
	secure      bool
	suggestions bool
	mu          sync.Mutex
	start       time.Time
	count       int
}

func (a *access) logger(c *gin.Context) *slog.Logger {
	return requestLogger(a.log, c)
}

func (a *access) signIn(c *gin.Context) {
	if a.db == nil || len(a.hash) == 0 {
		fail(c, http.StatusServiceUnavailable, "login_unavailable", "Akun admin belum dikonfigurasi.")
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(c, &input) || input.Username == "" || len(input.Username) > 128 || len(input.Password) == 0 || len(input.Password) > 72 {
		fail(c, http.StatusBadRequest, "invalid_login", "Isi nama pengguna dan kata sandi yang valid.")
		return
	}
	if !a.canAttempt(time.Now()) {
		c.Header("Retry-After", "60")
		fail(c, http.StatusTooManyRequests, "login_limit", "Terlalu banyak percobaan masuk. Coba lagi dalam satu menit.")
		return
	}
	passwordValid := bcrypt.CompareHashAndPassword(a.hash, []byte(input.Password)) == nil
	userValid := subtle.ConstantTimeCompare([]byte(a.user), []byte(input.Username)) == 1
	if !passwordValid || !userValid {
		fail(c, http.StatusUnauthorized, "invalid_credentials", "Nama pengguna atau kata sandi salah.")
		return
	}
	token := randomToken()
	now := time.Now().UTC()
	db := a.db.WithContext(c.Request.Context())
	if previous, err := c.Cookie(sessionCookie); err == nil {
		if err := db.Delete(&Session{}, "token_hash = ?", hashToken(previous)).Error; err != nil {
			a.logger(c).Error("admin session cleanup failed", "error", err)
			fail(c, http.StatusServiceUnavailable, "session_unavailable", "Sesi belum bisa dimulai. Coba lagi.")
			return
		}
	}
	session := Session{TokenHash: hashToken(token), Account: a.account, ExpiresAt: now.Add(sessionDuration)}
	if err := db.Create(&session).Error; err != nil {
		a.logger(c).Error("admin session creation failed", "error", err)
		fail(c, http.StatusServiceUnavailable, "session_unavailable", "Sesi belum bisa disimpan. Coba lagi.")
		return
	}
	db.Delete(&Session{}, "expires_at <= ?", now)
	a.setCookie(c, token, int(sessionDuration.Seconds()))
	a.respondSession(c)
}

func (a *access) respondSession(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"username": a.user, "suggestions": a.suggestions})
}

func (a *access) canAttempt(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Sub(a.start) >= time.Minute {
		a.start, a.count = now, 0
	}
	if a.count >= 12 {
		return false
	}
	a.count++
	return true
}

func (a *access) require(c *gin.Context) {
	token, err := c.Cookie(sessionCookie)
	if err != nil || len(token) != 64 || a.db == nil || len(a.hash) == 0 {
		fail(c, http.StatusUnauthorized, "session_required", "Masuk untuk membuka ruang kerja.")
		c.Abort()
		return
	}
	var session Session
	err = a.db.WithContext(c.Request.Context()).Take(&session,
		"token_hash = ? AND account = ? AND expires_at > ?", hashToken(token), a.account, time.Now().UTC()).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusUnauthorized, "session_required", "Sesi sudah berakhir. Masuk kembali untuk melanjutkan.")
		} else {
			a.logger(c).Error("admin session lookup failed", "error", err)
			fail(c, http.StatusServiceUnavailable, "session_unavailable", "Sesi belum bisa diperiksa. Coba lagi.")
		}
		c.Abort()
		return
	}
	c.Set("vacancy_session_hash", session.TokenHash)
	c.Next()
}

func (a *access) signOut(c *gin.Context) {
	if err := a.db.WithContext(c.Request.Context()).Delete(&Session{}, "token_hash = ?", c.GetString("vacancy_session_hash")).Error; err != nil {
		a.logger(c).Error("admin session signout failed", "error", err)
		fail(c, http.StatusServiceUnavailable, "session_unavailable", "Belum berhasil keluar. Coba lagi.")
		return
	}
	a.setCookie(c, "", -1)
	c.Status(http.StatusNoContent)
}

func (a *access) setCookie(c *gin.Context, token string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/api/v1",
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, MaxAge: age,
	})
}

func trustedMutation(origins []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		origin := c.GetHeader("Origin")
		if (origin != "" && !slices.Contains(origins, origin)) || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			fail(c, http.StatusForbidden, "invalid_origin", "Buka aplikasi dari alamat resminya.")
			c.Abort()
			return
		}
		c.Next()
	}
}

func randomToken() string {
	var data [32]byte
	rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

func hashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
