package aiclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/iF-2025/dewaloker-be/internal/vacancy"
)

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		ok         bool
	}{
		{"healthy", `{"service":"dewaloker-ai","status":"ok"}`, 200, true},
		{"not ready", `{}`, 503, false},
		{"wrong service", `{"service":"other","status":"ok"}`, 200, false},
		{"malformed", `not json`, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health/ready" {
					t.Errorf("path: %s", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			err := New(server.URL, time.Second).Check(context.Background())
			if (err == nil) != tc.ok {
				t.Fatalf("check error: %v", err)
			}
		})
	}
}
func TestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	if err := New(server.URL, 10*time.Millisecond).Check(context.Background()); err == nil {
		t.Fatal("expected timeout")
	}
}

func suggestServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tidy" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var sent map[string]string
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || sent["source_text"] != "sumber" || sent["requirements"] != "syarat" {
			t.Errorf("unexpected body %v %v", sent, err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestSuggest(t *testing.T) {
	fields := vacancy.Fields{"requirements": "syarat", "application": "lamar"}
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"ok", `{"requirements":"- syarat","application":"lamar"}`, 200, nil},
		{"disabled", `{"detail":{"code":"llm_disabled"}}`, 503, vacancy.ErrSuggestionsDisabled},
		{"rejected", `{"detail":{"code":"llm_rejected"}}`, 422, vacancy.ErrSuggestionRejected},
		{"unavailable", `{"detail":{"code":"llm_unavailable"}}`, 502, errAny},
		{"unknown field", `{"requirements":"a","application":"b","extra":"x"}`, 200, errAny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := suggestServer(t, tc.status, tc.body)
			defer server.Close()
			got, err := New(server.URL, time.Second).Suggest(context.Background(), "sumber", fields)
			switch {
			case tc.want == nil && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.want == errAny && err == nil:
				t.Fatal("expected an error")
			case tc.want != nil && tc.want != errAny && !errors.Is(err, tc.want):
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.name == "ok" && got.Requirements != "- syarat" {
				t.Fatalf("unexpected suggestion %+v", got)
			}
		})
	}
}

var errAny = errors.New("any error")

func TestSuggestAllowsOneAtATime(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"requirements":"","application":""}`))
	}))
	defer server.Close()
	client := New(server.URL, time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := client.Suggest(context.Background(), "s", vacancy.Fields{})
		done <- err
	}()
	<-entered
	if _, err := client.Suggest(context.Background(), "s", vacancy.Fields{}); !errors.Is(err, vacancy.ErrSuggestionsBusy) {
		t.Fatalf("second call should be busy, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
