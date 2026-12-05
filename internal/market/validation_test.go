package market

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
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
	}{
		{http.MethodGet, "/jobs/not-a-uuid", http.StatusNotFound},
		{http.MethodGet, "/jobs/not-a-uuid/applications/me", http.StatusOK},
		{http.MethodPut, "/hr/applications/invalid-id/read", http.StatusNotFound},
		{http.MethodDelete, "/people/invalid-id/follow", http.StatusNoContent},
		{http.MethodGet, "/chat/threads/invalid-id/messages", http.StatusNotFound},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Errorf("%s %s: expected %d, got %d (%s)", tc.method, tc.path, tc.status, w.Code, w.Body.String())
		}
	}
}
