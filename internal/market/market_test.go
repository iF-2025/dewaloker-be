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
	Register(router.Group("/api/v1"), db, nil, nil, false, nil)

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
	send("PUT", "/account/skills", map[string][]string{"skills": {"SQL", "Java", "personal@example.test"}}, seeker, 200)
	dashboard := send("GET", "/account/candidate-dashboard", nil, seeker, 200)
	if !bytes.Contains(dashboard.Body.Bytes(), []byte("Analis Uji")) ||
		bytes.Contains(dashboard.Body.Bytes(), []byte("personal@example.test")) {
		t.Fatalf("unexpected candidate dashboard: %s", dashboard.Body.String())
	}
	send("POST", "/jobs/"+id+"/applications", map[string]bool{"share_skills": true}, owner, 403)
	applied := send("POST", "/jobs/"+id+"/applications", map[string]bool{"share_skills": true}, seeker, 201)
	var application Application
	if err := json.Unmarshal(applied.Body.Bytes(), &application); err != nil ||
		len(application.MatchedSkills) != 1 || application.MatchedSkills[0] != "SQL" {
		t.Fatalf("unexpected application: %s", applied.Body.String())
	}
	send("POST", "/jobs/"+id+"/applications", map[string]bool{"share_skills": false}, seeker, 200)
	send("GET", "/jobs/"+id+"/applications/me", nil, seeker, 200)
	recruiter := send("GET", "/hr/applications?matched=1", nil, owner, 200)
	if !bytes.Contains(recruiter.Body.Bytes(), []byte(`"unread_matches":1`)) ||
		!bytes.Contains(recruiter.Body.Bytes(), []byte(`"matched_skills":["SQL"]`)) {
		t.Fatalf("HR did not receive the shared match: %s", recruiter.Body.String())
	}
	hidden := send("GET", "/hr/applications", nil, other, 200)
	if bytes.Contains(hidden.Body.Bytes(), []byte(application.ID)) {
		t.Fatal("another recruiter could see the application")
	}
	send("PUT", "/hr/applications/"+application.ID+"/read", nil, other, 404)
	send("PUT", "/hr/applications/"+application.ID+"/read", nil, owner, 204)
	recruiter = send("GET", "/hr/applications", nil, owner, 200)
	if !bytes.Contains(recruiter.Body.Bytes(), []byte(`"unread_matches":0`)) {
		t.Fatalf("matched application remained unread: %s", recruiter.Body.String())
	}

	current := func(cookie *http.Cookie) Account {
		t.Helper()
		var account Account
		response := send("GET", "/account/session", nil, cookie, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &account); err != nil || account.ID == "" {
			t.Fatalf("session did not identify the account: %s", response.Body.String())
		}
		return account
	}
	ownerAccount, seekerAccount := current(owner), current(seeker)
	send("PUT", "/people/"+ownerAccount.ID+"/follow", nil, seeker, 204)
	people := send("GET", "/people?following=1", nil, seeker, 200)
	if !bytes.Contains(people.Body.Bytes(), []byte(ownerAccount.ID)) || bytes.Contains(people.Body.Bytes(), []byte(ownerAccount.Email)) {
		t.Fatalf("unexpected directory: %s", people.Body.String())
	}
	send("DELETE", "/people/"+ownerAccount.ID+"/follow", nil, seeker, 204)
	var thread Thread
	chat := send("POST", "/people/"+ownerAccount.ID+"/thread", nil, seeker, 200)
	if err := json.Unmarshal(chat.Body.Bytes(), &thread); err != nil || thread.ID == "" {
		t.Fatalf("conversation was not created: %s", chat.Body.String())
	}
	reopened := send("POST", "/people/"+seekerAccount.ID+"/thread", nil, owner, 200)
	if !bytes.Contains(reopened.Body.Bytes(), []byte(thread.ID)) {
		t.Fatal("opening a direct conversation twice created a duplicate")
	}
	path := "/chat/threads/" + thread.ID + "/messages"
	payload := map[string]string{"id": "11111111-2222-4333-8444-666666666666", "body": "Halo dari pengujian."}
	send("POST", path, payload, seeker, 201)
	send("POST", path, payload, seeker, 200)
	send("GET", path, nil, other, 404)
	send("POST", path, payload, other, 404)
	messages := send("GET", path, nil, owner, 200)
	if bytes.Count(messages.Body.Bytes(), []byte("Halo dari pengujian.")) != 1 {
		t.Fatalf("duplicate or missing message: %s", messages.Body.String())
	}
	if !bytes.Contains(messages.Body.Bytes(), []byte(`"following":false`)) {
		t.Fatalf("expected following=false before follow: %s", messages.Body.String())
	}
	send("PUT", "/people/"+seekerAccount.ID+"/follow", nil, owner, 204)
	messages = send("GET", path, nil, owner, 200)
	if !bytes.Contains(messages.Body.Bytes(), []byte(`"following":true`)) {
		t.Fatalf("expected following=true after follow: %s", messages.Body.String())
	}
	send("DELETE", "/people/"+seekerAccount.ID+"/follow", nil, owner, 204)
	send("GET", "/chat/threads", nil, owner, 200)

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
