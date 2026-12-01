package market

import (
	"errors"
	"net/http"
	"net/mail"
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
		fail(c, 400, "Periksa data pendaftaran akun.")
		return
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	address, err := mail.ParseAddress(email)
	name := strings.TrimSpace(input.Name)
	if err != nil || address.Address != email || len(email) > 254 ||
		name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) ||
		(input.Role != seekerRole && input.Role != hrRole) {
		fail(c, 422, "Isi nama, alamat email yang valid, dan pilih jenis akun.")
		return
	}
	if len(input.Password) > 72 || utf8.RuneCountInString(input.Password) < 10 {
		fail(c, 422, "Gunakan kata sandi minimal 10 karakter dan maksimal 72 byte.")
		return
	}
	if !h.admitAuth(c, "register:"+email) {
		return
	}
	defer func() { <-h.authSlots }()

	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcryptCost)
	if err != nil {
		storageError(c)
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
		fail(c, 409, "Email sudah terdaftar. Masuk dengan akun tersebut.")
		return
	}
	if err != nil {
		storageError(c)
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
		fail(c, 400, "Periksa email dan kata sandi.")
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
		storageError(c)
		return
	}
	hash := dummyPasswordHash
	if err == nil {
		hash = []byte(a.PasswordHash)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) != nil || err != nil {
		fail(c, 401, "Email atau kata sandi salah.")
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
		storageError(c)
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

func (h *server) admitAuth(c *gin.Context, identity string) bool {
	now := time.Now()
	h.mu.Lock()
	w := h.attempts[identity]
	if now.After(w.reset) {
		w = window{now.Add(time.Minute), 0}
	}
	if len(h.attempts) >= 1024 {
		for key, value := range h.attempts {
			if now.After(value.reset) {
				delete(h.attempts, key)
			}
		}
	}
	_, previous := h.attempts[identity]
	allowed := w.count < 8 && (previous || len(h.attempts) < 1024)
	if allowed {
		w.count++
		h.attempts[identity] = w
	}
	h.mu.Unlock()
	if allowed {
		select {
		case h.authSlots <- struct{}{}:
			return true
		default:
		}
	}
	c.Header("Retry-After", "60")
	fail(c, 429, "Terlalu banyak percobaan. Coba lagi sebentar.")
	return false
}

func (h *server) authenticate(c *gin.Context) {
	token, err := c.Cookie(cookieName)
	if err != nil || len(token) != 52 {
		fail(c, 401, "Masuk untuk mengakses fitur ini.")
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
			fail(c, 401, "Sesi sudah berakhir. Masuk kembali.")
		} else {
			storageError(c)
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
		storageError(c)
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
