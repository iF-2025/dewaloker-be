package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type fakeAI struct {
	err   error
	delay time.Duration
}

func (f fakeAI) Check(ctx context.Context) error {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.err
}
func testConfig() config.Config {
	return config.Config{Environment: "test", CORSOrigins: []string{"http://localhost:3000"}, AITimeout: time.Second}
}
func TestLiveAndNotFound(t *testing.T) {
	router := New(testConfig(), Dependencies{})
	for path, code := range map[string]int{"/health/live": 200, "/health/ready": 503, "/api/v1/meta": 200, "/missing": 404} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code || w.Header().Get("X-Request-ID") == "" {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}
func TestReadinessWithDatabase(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	router := New(testConfig(), Dependencies{DB: db, AI: fakeAI{}})
	mock.ExpectPing()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/health/ready", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	mock.ExpectPing().WillReturnError(errors.New("offline"))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/health/ready", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestStatusReportsDependencyFailure(t *testing.T) {
	router := New(testConfig(), Dependencies{AI: fakeAI{err: errors.New("offline")}})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/status", nil))
	var body struct {
		Services []ServiceStatus `json:"services"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Services) != 3 || body.Services[0].Status != "ok" || body.Services[1].Status != "unavailable" || body.Services[2].Status != "unavailable" {
		t.Fatalf("%+v", body)
	}
}
func TestCORS(t *testing.T) {
	router := New(testConfig(), Dependencies{})
	for origin, code := range map[string]int{"http://localhost:3000": 204, "https://untrusted.example": 403} {
		req := httptest.NewRequest("OPTIONS", "/api/v1/status", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "GET")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("origin %s: %d", origin, w.Code)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	router := New(testConfig(), Dependencies{})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/health/live", nil))
	expected := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-store",
	}
	for key, want := range expected {
		if got := w.Header().Get(key); got != want {
			t.Errorf("header %s = %q, want %q", key, got, want)
		}
	}
}

func TestStructuredPanicRecovery(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router := New(testConfig(), Dependencies{Logger: logger})
	router.GET("/boom", func(_ *gin.Context) { panic("unexpected nil state") })

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/boom", nil))
	if w.Code != 500 {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	if body.Error.Code != "internal_error" || body.Error.Message == "" {
		t.Fatalf("unexpected panic payload: %+v", body.Error)
	}
	if !strings.Contains(logs.String(), `"panic recovered"`) || !strings.Contains(logs.String(), w.Header().Get("X-Request-ID")) {
		t.Fatalf("expected structured panic log with request_id, got: %s", logs.String())
	}
}

func TestStatusChecksDependenciesConcurrently(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing().WillDelayFor(100 * time.Millisecond)

	router := New(testConfig(), Dependencies{DB: db, AI: fakeAI{delay: 100 * time.Millisecond}})
	start := time.Now()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/status", nil))
	elapsed := time.Since(start)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if elapsed >= 180*time.Millisecond {
		t.Fatalf("expected concurrent checks (<180ms), took %v", elapsed)
	}
	var body struct {
		Services []ServiceStatus `json:"services"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Services) != 3 || body.Services[1].Status != "ok" || body.Services[2].Status != "ok" {
		t.Fatalf("unexpected statuses: %+v", body.Services)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
