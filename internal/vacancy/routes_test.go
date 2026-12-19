package vacancy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"github.com/iF-2025/dewaloker-be/internal/database"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type fixedExtractor struct{}

func (fixedExtractor) Extract(_ context.Context, _ string, input []byte) (Extraction, error) {
	var body struct {
		Text string
	}
	if err := json.Unmarshal(input, &body); err != nil {
		return Extraction{}, err
	}
	return Extraction{SourceText: body.Text, Method: "segment-classifier", Fields: map[string]Evidence{
		"position":     {"Staf Gudang", "Posisi: Staf Gudang"},
		"company":      {"PT Rekaan", "Perusahaan: PT Rekaan"},
		"location":     {"Surabaya", "Lokasi: Surabaya"},
		"requirements": {}, "deadline": {}, "application": {},
	}}, nil
}

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required")
	}
	probe := config.Config{DatabaseURL: dsn, DBMaxOpen: 4, DBMaxIdle: 2}
	control, err := database.Open(probe)
	if err != nil {
		t.Fatal(err)
	}
	schema := "vacancy_test_" + randomToken()[:16]
	if err := control.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		control.Exec("DROP SCHEMA " + schema + " CASCADE")
		conn, _ := control.DB()
		_ = conn.Close()
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	options := parsed.Query()
	options.Set("search_path", schema)
	parsed.RawQuery = options.Encode()
	probe.DatabaseURL = parsed.String()
	db, err := database.Open(probe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn, _ := db.DB()
		_ = conn.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestReviewWorkflow(t *testing.T) {
	db := openTestDB(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	Register(router.Group("/api/v1"), db, fixedExtractor{}, Credentials{Username: "admin", PasswordHash: string(hash)})
	var cookie *http.Cookie
	send := func(method, route, contentType string, body []byte, key string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+route, bytes.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if key != "" {
			req.Header.Set("X-Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s returned %d: %s", method, route, w.Code, w.Body.String())
		}
		if cookies := w.Result().Cookies(); len(cookies) > 0 && cookies[0].MaxAge > 0 {
			cookie = cookies[0]
		}
		return w.Body.Bytes()
	}

	send("GET", "/drafts", "", nil, "", 401)
	send("POST", "/session", "application/json", []byte(`{"username":"admin","password":"test-password"}`), "", 200)
	const id = "11111111-2222-4333-8444-555555555555"
	const another = "11111111-2222-4333-8444-666666666666"
	const fallback = "11111111-2222-4333-8444-777777777777"
	text := []byte("Posisi: Staf Gudang\nPerusahaan: PT Rekaan\nLokasi: Surabaya")
	send("POST", "/drafts", "text/plain", text, id, 201)
	send("POST", "/drafts", "text/plain", text, id, 200)
	send("POST", "/drafts", "text/plain", []byte("Different source"), id, 409)
	result := send("POST", "/drafts", "text/plain", text, another, 201)
	var duplicate Detail
	if err := json.Unmarshal(result, &duplicate); err != nil || len(duplicate.Duplicates) != 1 || duplicate.Duplicates[0].ID != id {
		t.Fatalf("unexpected duplicate response: %s", result)
	}
	result = send("POST", "/drafts", "text/plain", []byte("Materi untuk diperiksa manual"), fallback, 201)
	var manual Detail
	if err := json.Unmarshal(result, &manual); err != nil || len(manual.Warnings) != 1 ||
		manual.Fields["position"] != "" || manual.SourceText != "Materi untuk diperiksa manual" {
		t.Fatalf("unsupported extraction must leave a recoverable draft: %s", result)
	}
	send("POST", "/drafts/"+id+"/approve", "application/json", []byte(`{"fields":{},"revision":1}`), "", 422)
	body := []byte(`{"fields":{"position":"Staf Gudang","company":"PT Rekaan","location":"Surabaya","requirements":"Lulusan SMA","deadline":"2026-12-31","application":"Kirim ke kerja@rekaan.example"},"revision":1}`)
	result = send("POST", "/drafts/"+id+"/approve", "application/json", body, "", 200)
	var approved Detail
	if err := json.Unmarshal(result, &approved); err != nil || approved.Status != approvedStatus || approved.ApprovedAt == nil {
		t.Fatalf("unexpected approval response: %s", result)
	}
	send("POST", "/drafts/"+id+"/approve", "application/json", body, "", 200)
	send("PUT", "/drafts/"+id, "application/json", body, "", 409)
	send("GET", "/drafts/"+id, "", nil, "", 200)
	send("DELETE", "/session", "", nil, "", 204)
	send("GET", "/drafts/"+id, "", nil, "", 401)
}

func TestValidationRejectsInvalidDateAndMissingDestination(t *testing.T) {
	issues := inspect(Fields{"deadline": "2026-02-29", "application": "Kirim CV segera"})
	if len(issues) != 6 || issues[4].Code != "invalid_date" || issues[5].Code != "missing_destination" {
		t.Fatalf("unexpected issues: %+v", issues)
	}
}

func TestTrustedMutationMiddlewareIsScopedToVacancyGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := router.Group("/api/v1")
	Register(api, nil, nil, Credentials{Origins: []string{"http://localhost:3000"}})
	api.POST("/sibling", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Untrusted origin on vacancy mutation must be rejected with 403.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/session", nil)
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin on vacancy route, got %d", w.Code)
	}

	// Cross-site Sec-Fetch-Site must be rejected with 403.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/session", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site vacancy mutation, got %d", w.Code)
	}

	// Sibling route registered later on /api/v1 must not inherit vacancy middleware.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/sibling", nil)
	req.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected sibling route to remain isolated, got %d", w.Code)
	}
}

func TestDraftUpdatedOrderIndex(t *testing.T) {
	s, err := schema.Parse(&Draft{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	var idx *schema.Index
	for _, candidate := range s.ParseIndexes() {
		if candidate.Name == "idx_drafts_updated_order" {
			idx = candidate
			break
		}
	}
	if idx == nil || len(idx.Fields) != 2 || idx.Fields[0].DBName != "updated_at" || idx.Fields[1].DBName != "id" {
		t.Fatalf("unexpected idx_drafts_updated_order definition: %+v", idx)
	}
}

func TestRespondScansDuplicatesInBatches(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}

	currentID := "11111111-2222-4333-8444-555555555555"
	rows := sqlmock.NewRows([]string{"id", "fields", "status"})
	for i := range 6 {
		id := "11111111-2222-4333-8444-66666666666" + string(rune('0'+i))
		rows.AddRow(id, []byte(`{"position":"Staf Gudang","company":"PT Rekaan","location":"Surabaya"}`), draftStatus)
	}
	mock.ExpectQuery(`SELECT "id","fields","status" FROM "drafts" WHERE .* ORDER BY "drafts"\."id" LIMIT \$2`).
		WithArgs(currentID, 200).
		WillReturnRows(rows)

	h := &handler{db: db}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/drafts/"+currentID, nil)
	h.respond(c, http.StatusOK, &Draft{
		ID: currentID,
		Fields: Fields{
			"position": "Staf Gudang",
			"company":  "PT Rekaan",
			"location": "Surabaya",
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var detail Detail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Duplicates) != 5 {
		t.Fatalf("expected top 5 duplicates, got %d", len(detail.Duplicates))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type tidyStub struct {
	fixedExtractor
	result Suggestion
	err    error
}

func (s tidyStub) Suggest(_ context.Context, _ string, _ Fields) (Suggestion, error) {
	return s.result, s.err
}

func TestSuggestions(t *testing.T) {
	db := openTestDB(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	build := func(extractor Extractor, enabled bool) *gin.Engine {
		router := gin.New()
		Register(router.Group("/api/v1"), db, extractor, Credentials{Username: "admin", PasswordHash: string(hash), Suggestions: enabled})
		return router
	}
	var cookie *http.Cookie
	send := func(router *gin.Engine, method, route, contentType string, body []byte, key string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+route, bytes.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if key != "" {
			req.Header.Set("X-Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s returned %d: %s", method, route, w.Code, w.Body.String())
		}
		if cookies := w.Result().Cookies(); len(cookies) > 0 && cookies[0].MaxAge > 0 {
			cookie = cookies[0]
		}
		return w.Body.Bytes()
	}

	enabled := build(tidyStub{result: Suggestion{Requirements: "- Lulusan SMA", Application: "Kirim ke kerja@rekaan.example"}}, true)
	send(enabled, "POST", "/drafts/11111111-2222-4333-8444-555555555555/suggestions", "", nil, "", 401)
	login := []byte(`{"username":"admin","password":"test-password"}`)
	if got := send(enabled, "POST", "/session", "application/json", login, "", 200); !bytes.Contains(got, []byte(`"suggestions":true`)) {
		t.Fatalf("sign-in should advertise suggestions: %s", got)
	}
	if got := send(enabled, "GET", "/session", "", nil, "", 200); !bytes.Contains(got, []byte(`"suggestions":true`)) {
		t.Fatalf("session should advertise suggestions: %s", got)
	}

	const id = "11111111-2222-4333-8444-555555555555"
	send(enabled, "POST", "/drafts", "text/plain", []byte("Posisi: Staf Gudang\nPerusahaan: PT Rekaan\nLokasi: Surabaya"), id, 201)
	// Requirements and application are empty, so there is nothing to tidy yet.
	send(enabled, "POST", "/drafts/"+id+"/suggestions", "", nil, "", 422)
	fields := []byte(`{"fields":{"position":"Staf Gudang","company":"PT Rekaan","location":"Surabaya","requirements":"sma","deadline":"2026-12-31","application":"kerja@rekaan.example"},"revision":1}`)
	send(enabled, "PUT", "/drafts/"+id, "application/json", fields, "", 200)

	got := send(enabled, "POST", "/drafts/"+id+"/suggestions", "", nil, "", 200)
	if !bytes.Contains(got, []byte("Lulusan SMA")) {
		t.Fatalf("unexpected suggestion: %s", got)
	}
	// The suggestion is advice only: the stored draft must be unchanged.
	if stored := send(enabled, "GET", "/drafts/"+id, "", nil, "", 200); !bytes.Contains(stored, []byte(`"requirements":"sma"`)) {
		t.Fatalf("suggestion must not change the draft: %s", stored)
	}

	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"rejected":    {ErrSuggestionRejected, 422},
		"busy":        {ErrSuggestionsBusy, 429},
		"disabled":    {ErrSuggestionsDisabled, 503},
		"unavailable": {errors.New("boom"), 502},
	} {
		t.Run(name, func(t *testing.T) {
			send(build(tidyStub{err: tc.err}, true), "POST", "/drafts/"+id+"/suggestions", "", nil, "", tc.want)
		})
	}

	// Switched off by flag, or by an extractor that cannot suggest.
	send(build(tidyStub{}, false), "POST", "/drafts/"+id+"/suggestions", "", nil, "", 503)
	send(build(fixedExtractor{}, true), "POST", "/drafts/"+id+"/suggestions", "", nil, "", 503)

	send(enabled, "POST", "/drafts/"+id+"/approve", "application/json", []byte(`{"fields":{"position":"Staf Gudang","company":"PT Rekaan","location":"Surabaya","requirements":"sma","deadline":"2026-12-31","application":"kerja@rekaan.example"},"revision":2}`), "", 200)
	send(enabled, "POST", "/drafts/"+id+"/suggestions", "", nil, "", 409)
}
