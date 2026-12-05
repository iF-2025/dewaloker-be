package market

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func openMockDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return db, mock
}

func TestMessagesIncludesFollowingStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, mock := openMockDB(t)
	h := &server{db: db}

	selfID := "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	otherID := "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	threadID := "TTTTTTTTTTTTTTTTTTTTTTTTTT"
	now := time.Now().UTC()

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "market_threads"`)).
		WithArgs(threadID, selfID, selfID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "first_id", "second_id", "updated_at"}).
			AddRow(threadID, selfID, otherID, now))

	mock.ExpectQuery(`SELECT market_accounts\.id, market_accounts\.name, market_accounts\.role, market_follows\.followed_id IS NOT NULL AS following FROM "market_accounts" LEFT JOIN market_follows`).
		WithArgs(selfID, otherID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "role", "following"}).
			AddRow(otherID, "Rekan HR", hrRole, true))

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "market_messages"`)).
		WithArgs(threadID, 41).
		WillReturnRows(sqlmock.NewRows([]string{"id", "thread_id", "sender_id", "request_id", "body", "created_at"}).
			AddRow(int64(1), threadID, otherID, "11111111-2222-4333-8444-555555555555", "Halo", now))

	router := gin.New()
	router.GET("/chat/threads/:id/messages", func(c *gin.Context) {
		c.Set("market.account", Account{ID: selfID, Name: "Pelamar", Role: seekerRole})
		h.messages(c)
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/chat/threads/"+threadID+"/messages", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var payload struct {
		Other   person    `json:"other"`
		Items   []Message `json:"items"`
		HasMore bool      `json:"has_more"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Other.Following || payload.Other.ID != otherID || len(payload.Items) != 1 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
