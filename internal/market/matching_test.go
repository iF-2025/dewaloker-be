package market

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestHRApplicationsCountSkipsAccountsJoin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, mock := openMockDB(t)
	h := &server{db: db}

	ownerID := "AAAAAAAAAAAAAAAAAAAAAAAAAA"

	// Expect unread matches count to join market_jobs only (without market_accounts).
	mock.ExpectQuery(`SELECT count\(\*\) FROM "market_applications" JOIN market_jobs ON market_jobs\.id = market_applications\.job_id WHERE`).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))

	mock.ExpectQuery(`SELECT market_applications\.\*, market_jobs\.title AS job_title, market_jobs\.company, market_accounts\.name AS candidate_name FROM "market_applications"`).
		WithArgs(ownerID, 26).
		WillReturnRows(sqlmock.NewRows([]string{"id", "job_id", "candidate_id", "shared", "matched_skills", "created_at", "read_at", "job_title", "company", "candidate_name"}))

	router := gin.New()
	router.GET("/hr/applications", func(c *gin.Context) {
		c.Set("market.account", Account{ID: ownerID, Name: "HR", Role: hrRole})
		h.hrApplications(c)
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hr/applications", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var payload struct {
		Items         []applicationDetail `json:"items"`
		HasMore       bool                `json:"has_more"`
		UnreadMatches int64               `json:"unread_matches"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.UnreadMatches != 3 || payload.HasMore || len(payload.Items) != 0 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
