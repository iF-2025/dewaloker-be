package aiclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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
