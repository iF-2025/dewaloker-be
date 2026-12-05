package market

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/schema"
)

func TestValidRecordID(t *testing.T) {
	if !validRecordID(newID()) {
		t.Fatal("newID() must be accepted by validRecordID")
	}
	for _, invalid := range []string{
		"",
		"short",
		"aaaaaaaaaaaaaaaaaaaaaaaaaa",
		"01234567890123456789012345",
		"AAAAAAAAAAAAAAAAAAAAAAAAA8",
		"AAAAAAAAAAAAAAAAAAAAAAAAAAA",
	} {
		if validRecordID(invalid) {
			t.Errorf("expected invalid record ID: %q", invalid)
		}
	}
}

func TestFailFastInvalidRouteIDsAvoidDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &server{} // nil db ensures any DB query would panic
	router := gin.New()
	router.GET("/jobs/:id", h.publicJob)
	router.GET("/jobs/:id/applications/me", func(c *gin.Context) {
		c.Set("market.account", Account{ID: newID(), Role: seekerRole})
		h.myApplication(c)
	})
	router.PUT("/hr/applications/:id/read", func(c *gin.Context) {
		c.Set("market.account", Account{ID: newID(), Role: hrRole})
		h.readApplication(c)
	})
	router.DELETE("/people/:id/follow", func(c *gin.Context) {
		c.Set("market.account", Account{ID: newID(), Role: seekerRole})
		h.unfollow(c)
	})
	router.GET("/chat/threads/:id/messages", func(c *gin.Context) {
		c.Set("market.account", Account{ID: newID(), Role: seekerRole})
		h.messages(c)
	})

	cases := []struct {
		method string
		path   string
		status int
		code   string
	}{
		{http.MethodGet, "/jobs/not-a-uuid", http.StatusNotFound, "job_not_found"},
		{http.MethodGet, "/jobs/not-a-uuid/applications/me", http.StatusOK, ""},
		{http.MethodPut, "/hr/applications/invalid-id/read", http.StatusNotFound, "application_not_found"},
		{http.MethodDelete, "/people/invalid-id/follow", http.StatusNoContent, ""},
		{http.MethodGet, "/chat/threads/invalid-id/messages", http.StatusNotFound, "thread_not_found"},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s: expected %d, got %d (%s)", tc.method, tc.path, tc.status, w.Code, w.Body.String())
		}
		if tc.code != "" {
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s %s: invalid error JSON: %v", tc.method, tc.path, err)
			}
			if body.Error.Code != tc.code || body.Error.Message == "" {
				t.Errorf("%s %s: expected code=%q with message, got %+v", tc.method, tc.path, tc.code, body.Error)
			}
		}
	}
}

func TestCompositeSchemaIndexes(t *testing.T) {
	checkIndex := func(model any, indexName string, wantCols []string) {
		t.Helper()
		s, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
		if err != nil {
			t.Fatal(err)
		}
		var idx *schema.Index
		for _, candidate := range s.ParseIndexes() {
			if candidate.Name == indexName {
				idx = candidate
				break
			}
		}
		if idx == nil {
			t.Fatalf("missing index %q on %s", indexName, s.Table)
		}
		if len(idx.Fields) != len(wantCols) {
			t.Fatalf("index %q has %d fields, want %d", indexName, len(idx.Fields), len(wantCols))
		}
		for i, col := range wantCols {
			if idx.Fields[i].DBName != col {
				t.Errorf("index %q field[%d] = %q, want %q", indexName, i, idx.Fields[i].DBName, col)
			}
		}
	}
	checkIndex(&Message{}, "idx_market_messages_thread_id_desc", []string{"thread_id", "id"})
	checkIndex(&Job{}, "idx_market_jobs_public_order", []string{"status", "published_at", "id"})
	checkIndex(&Job{}, "idx_market_jobs_owner_order", []string{"owner_id", "updated_at", "id"})
}
