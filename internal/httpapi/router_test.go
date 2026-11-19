package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type fakeAI struct{ err error }

func (f fakeAI) Check(context.Context) error { return f.err }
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
