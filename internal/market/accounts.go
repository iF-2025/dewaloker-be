package market

import (
	"errors"
	"math"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const bcryptCost = 11

var dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("unused-password-for-absent-accounts"), bcryptCost)

func (h *server) register(c *gin.Context) {
	var input struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !readJSON(c, &input, 8192) {
		fail(c, 400, "invalid_registration", "Periksa data pendaftaran akun.")
		return
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	address, err := mail.ParseAddress(email)
	name := strings.TrimSpace(input.Name)
	if err != nil || address.Address != email || len(email) > 254 ||
		name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) ||
		(input.Role != seekerRole && input.Role != hrRole) {
		fail(c, 422, "invalid_account", "Isi nama, alamat email yang valid, dan pilih jenis akun.")
		return
	}
	if len(input.Password) > 72 || utf8.RuneCountInString(input.Password) < 10 {
		fail(c, 422, "invalid_password", "Gunakan kata sandi minimal 10 karakter dan maksimal 72 byte.")
		return
	}
	if !h.admitAuth(c, "register:"+email) {
		return
	}
	defer func() { <-h.authSlots }()

	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcryptCost)
	if err != nil {
		h.storageError(c, err)
		return
	}
	a := Account{ID: newID(), Name: name, Email: email, PasswordHash: string(hash), Role: input.Role}
	var token string
	now := time.Now().UTC()
	err = h.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "email"}}, DoNothing: true,
		}).Create(&a)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errEmailUsed
		}
		var err error
		token, err = issueSession(tx, a.ID, now)
		return err
	})
	if errors.Is(err, errEmailUsed) {
		fail(c, 409, "email_taken", "Email sudah terdaftar. Masuk dengan akun tersebut.")
		return
	}
	if err != nil {
		h.storageError(c, err)
		return
	}
	h.setCookie(c, token, int(sessionAge.Seconds()))
	c.JSON(201, a)
}

var errEmailUsed = errors.New("email already registered")

func (h *server) login(c *gin.Context) {
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !readJSON(c, &input, 8192) || len(input.Email) > 254 || len(input.Password) > 72 {
		fail(c, 400, "invalid_login", "Periksa email dan kata sandi.")
		return
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	if !h.admitAuth(c, "login:"+email) {
		return
	}
	defer func() { <-h.authSlots }()

	var a Account
	db := h.db.WithContext(c.Request.Context())
	err := db.Take(&a, "email = ?", email).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		h.storageError(c, err)
		return
	}
	hash := dummyPasswordHash
	if err == nil {
		hash = []byte(a.PasswordHash)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) != nil || err != nil {
		fail(c, 401, "invalid_credentials", "Email atau kata sandi salah.")
		return
	}
	now := time.Now().UTC()
	var token string
	err = db.Transaction(func(tx *gorm.DB) error {
		if previous, err := c.Cookie(cookieName); err == nil && len(previous) == 52 {
			if err := tx.Delete(&Session{}, "token_hash = ?", tokenHash(previous)).Error; err != nil {
				return err
			}
		}
		var err error
		token, err = issueSession(tx, a.ID, now)
		return err
	})
	if err != nil {
		h.storageError(c, err)
		return
	}
	db.Delete(&Session{}, "expires_at <= ?", now)
	h.setCookie(c, token, int(sessionAge.Seconds()))
	c.JSON(200, a)
}

func issueSession(db *gorm.DB, id string, now time.Time) (string, error) {
	token := newID() + newID()
	return token, db.Create(&Session{
		TokenHash: tokenHash(token), AccountID: id, ExpiresAt: now.Add(sessionAge),
	}).Error
}

const (
	maxAuthAttempts = 8
	maxAuthEntries  = 1024
	authWindow      = time.Minute
)

func (h *server) admitAuth(c *gin.Context, identity string) bool {
	select {
	case h.authSlots <- struct{}{}:
	default:
		c.Header("Retry-After", "5")
		fail(c, 503, "auth_busy", "Layanan autentikasi sedang sibuk. Coba lagi sebentar.")
		return false
	}

	allowed, retryAfter := h.allowAttempt(identity, time.Now())
	if allowed {
		return true
	}
	<-h.authSlots
	c.Header("Retry-After", strconv.Itoa(retryAfter))
	fail(c, 429, "rate_limited", "Terlalu banyak percobaan. Coba lagi sebentar.")
	return false
}

func (h *server) allowAttempt(identity string, now time.Time) (bool, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.attempts == nil {
		h.attempts = make(map[string]window)
	}
	w, exists := h.attempts[identity]
	if !exists || !now.Before(w.reset) {
		w = window{reset: now.Add(authWindow), count: 0}
	}
	if !exists && len(h.attempts) >= maxAuthEntries {
		for key, value := range h.attempts {
			if !now.Before(value.reset) {
				delete(h.attempts, key)
			}
		}
		if len(h.attempts) >= maxAuthEntries {
			var oldestKey string
			var oldestReset time.Time
			for key, value := range h.attempts {
				if oldestKey == "" || value.reset.Before(oldestReset) {
					oldestKey, oldestReset = key, value.reset
				}
			}
			if oldestKey != "" {
				delete(h.attempts, oldestKey)
			}
		}
	}
	if w.count >= maxAuthAttempts {
		remaining := int(math.Ceil(w.reset.Sub(now).Seconds()))
		if remaining < 1 {
			remaining = 1
		}
		return false, remaining
	}
	w.count++
	h.attempts[identity] = w
	return true, 0
}

func (h *server) authenticate(c *gin.Context) {
	token, err := c.Cookie(cookieName)
	if err != nil || len(token) != 52 {
		fail(c, 401, "session_required", "Masuk untuk mengakses fitur ini.")
		c.Abort()
		return
	}
	var a Account
	hash := tokenHash(token)
	err = h.db.WithContext(c.Request.Context()).Model(&Account{}).
		Joins("JOIN market_sessions ON market_sessions.account_id = market_accounts.id").
		Where("market_sessions.token_hash = ? AND market_sessions.expires_at > ?", hash, time.Now().UTC()).
		Take(&a).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, 401, "session_expired", "Sesi sudah berakhir. Masuk kembali.")
		} else {
			h.storageError(c, err)
		}
		c.Abort()
		return
	}
	c.Set("market.account", a)
	c.Set("market.session", hash)
	c.Next()
}

func currentAccount(c *gin.Context) Account {
	return c.MustGet("market.account").(Account)
}

func (h *server) logout(c *gin.Context) {
	if err := h.db.WithContext(c.Request.Context()).Delete(&Session{}, "token_hash = ?", c.GetString("market.session")).Error; err != nil {
		h.storageError(c, err)
		return
	}
	h.setCookie(c, "", -1)
	c.Status(204)
}

func (h *server) setCookie(c *gin.Context, token string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: cookieName, Value: token, Path: "/api/v1", HttpOnly: true,
		Secure: h.secure, SameSite: http.SameSiteStrictMode, MaxAge: age,
	})
}
