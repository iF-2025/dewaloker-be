package market

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAllowAttemptEvictsWhenFullWithoutGlobalLockout(t *testing.T) {
	h := &server{attempts: make(map[string]window)}
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	for i := range maxAuthEntries {
		allowed, retry := h.allowAttempt(fmt.Sprintf("login:spray-%d@example.test", i), base.Add(time.Duration(i)*time.Millisecond))
		if !allowed || retry != 0 {
			t.Fatalf("spray entry %d should be allowed", i)
		}
	}
	if len(h.attempts) != maxAuthEntries {
		t.Fatalf("expected %d entries, got %d", maxAuthEntries, len(h.attempts))
	}

	allowed, retry := h.allowAttempt("login:legit@example.test", base.Add(2*time.Second))
	if !allowed || retry != 0 {
		t.Fatalf("legitimate user should not be locked out when attempts map is full")
	}
	if len(h.attempts) != maxAuthEntries {
		t.Fatalf("expected map size capped at %d, got %d", maxAuthEntries, len(h.attempts))
	}
	if _, exists := h.attempts["login:spray-0@example.test"]; exists {
		t.Fatal("expected oldest entry to be evicted")
	}
}

func TestAllowAttemptDynamicRetryAfterAndReset(t *testing.T) {
	h := &server{attempts: make(map[string]window)}
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	for range maxAuthAttempts {
		if allowed, _ := h.allowAttempt("login:user@example.test", base); !allowed {
			t.Fatal("expected attempt within limit to be allowed")
		}
	}
	allowed, retry := h.allowAttempt("login:user@example.test", base.Add(45*time.Second))
	if allowed || retry != 15 {
		t.Fatalf("expected blocked with retry=15s, got allowed=%v retry=%d", allowed, retry)
	}
	allowed, retry = h.allowAttempt("login:user@example.test", base.Add(time.Minute))
	if !allowed || retry != 0 {
		t.Fatalf("expected window to reset after 1 minute, got allowed=%v retry=%d", allowed, retry)
	}
}

func TestAdmitAuthBusySlotDoesNotConsumeQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &server{authSlots: make(chan struct{}, 1), attempts: make(map[string]window)}
	h.authSlots <- struct{}{}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/account/session", nil)

	if h.admitAuth(c, "login:user@example.test") {
		t.Fatal("expected rejection when auth slots are full")
	}
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when auth slots are saturated, got %d", w.Code)
	}
	if h.attempts["login:user@example.test"].count != 0 {
		t.Fatalf("busy slot should not consume user quota, got count=%d", h.attempts["login:user@example.test"].count)
	}

	<-h.authSlots
	for range maxAuthAttempts {
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/account/session", nil)
		if !h.admitAuth(c, "login:user@example.test") {
			t.Fatal("expected attempt to succeed")
		}
		<-h.authSlots
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/account/session", nil)
	if h.admitAuth(c, "login:user@example.test") {
		t.Fatal("expected 429 after max attempts")
	}
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", w.Code)
	}
	retry, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || retry < 1 || retry > 60 {
		t.Fatalf("unexpected Retry-After header: %q", w.Header().Get("Retry-After"))
	}
	if len(h.authSlots) != 0 {
		t.Fatal("rate-limited request leaked an auth slot")
	}
}
