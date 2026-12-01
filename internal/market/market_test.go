package market

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/iF-2025/dewaloker-be/internal/config"
	"github.com/iF-2025/dewaloker-be/internal/database"
)

func TestPublishingAndAccountOwnership(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required")
	}
	cfg := config.Config{DatabaseURL: dsn, DBMaxOpen: 4, DBMaxIdle: 2}
	control, err := database.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema := "market_test_" + tokenHash(newID())[:16]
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
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	cfg.DatabaseURL = parsed.String()
	db, err := database.Open(cfg)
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
	router := gin.New()
	Register(router.Group("/api/v1"), db, nil, nil, false)

	send := func(method, path string, content any, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(content)
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: got %d, expected %d (%s)", method, path, out.Code, status, out.Body.String())
		}
		return out
	}

	account := func(email, role string) *http.Cookie {
		t.Helper()
		result := send("POST", "/accounts", map[string]string{
			"name": "Synthetic Test", "email": email, "password": "demo-password-only", "role": role,
		}, nil, 201)
		return result.Result().Cookies()[0]
	}
	owner := account("owner@example.test", hrRole)
	other := account("other@example.test", hrRole)
	seeker := account("seeker@example.test", seekerRole)
	send("GET", "/hr/jobs", nil, seeker, 403)
	send("GET", "/account/session", nil, nil, 401)
	send("POST", "/account/cv-review", nil, nil, 401)

	const id = "11111111-2222-4333-8444-555555555555"
	lat, lng := -7.26, 112.75
	input := jobInput{
		ID: id, Status: "draft",
		JobFields: JobFields{Title: "Analis Uji", Company: "PT Rekaan", Location: "Surabaya",
			Kind: "full-time", Requirements: "Gunakan SQL.", Application: "work@example.test",
			Latitude: &lat, Longitude: &lng},
	}
	send("POST", "/hr/jobs", input, owner, 201)
	send("POST", "/hr/jobs", input, owner, 200)
	send("GET", "/jobs/"+id, nil, nil, 404)
	input.Revision, input.Status = 1, "published"
	send("PUT", "/hr/jobs/"+id, input, other, 404)
	send("PUT", "/hr/jobs/"+id, input, owner, 200)
	send("GET", "/jobs/"+id, nil, nil, 200)
	list := send("GET", "/jobs?map=1&q=Analis&location=Surabaya", nil, nil, 200)
	var response struct{ Items []Job }
	if err := json.Unmarshal(list.Body.Bytes(), &response); err != nil || len(response.Items) != 1 || response.Items[0].Latitude == nil {
		t.Fatalf("map listing did not contain the published job: %s", list.Body.String())
	}
	send("PUT", "/hr/jobs/"+id, input, owner, 409)
	input.Revision, input.Status = 2, "draft"
	send("PUT", "/hr/jobs/"+id, input, owner, 200)
	send("GET", "/jobs/"+id, nil, nil, 404)
}
