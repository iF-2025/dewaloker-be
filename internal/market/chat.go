package market

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Thread struct {
	ID        string    `gorm:"size:26;primaryKey" json:"id"`
	FirstID   string    `gorm:"size:26;not null;index;uniqueIndex:market_thread_pair" json:"-"`
	SecondID  string    `gorm:"size:26;not null;index;uniqueIndex:market_thread_pair" json:"-"`
	UpdatedAt time.Time `gorm:"index" json:"updated_at"`
}

func (Thread) TableName() string { return "market_threads" }

type Message struct {
	ID        int64     `gorm:"primaryKey;index:idx_market_messages_thread_id_desc,priority:2,sort:desc" json:"id"`
	ThreadID  string    `gorm:"size:26;not null;index;uniqueIndex:market_message_once;index:idx_market_messages_thread_id_desc,priority:1" json:"-"`
	SenderID  string    `gorm:"size:26;not null;uniqueIndex:market_message_once" json:"sender_id"`
	RequestID string    `gorm:"size:36;not null;uniqueIndex:market_message_once" json:"-"`
	Body      string    `gorm:"not null" json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

func (Message) TableName() string { return "market_messages" }

type threadSummary struct {
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
	OtherID   string    `json:"other_id"`
	OtherName string    `json:"other_name"`
	Preview   string    `json:"preview"`
}

func (h *server) openThread(c *gin.Context) {
	account, ok := h.target(c)
	if !ok {
		return
	}
	self := currentAccount(c).ID
	thread := Thread{ID: newID(), FirstID: min(self, account.ID), SecondID: max(self, account.ID)}
	db := h.db.WithContext(c.Request.Context())
	target := clause.OnConflict{Columns: []clause.Column{{Name: "first_id"}, {Name: "second_id"}}, DoNothing: true}
	insert := db.Clauses(target).Create(&thread)
	if insert.Error != nil {
		h.storageError(c, insert.Error)
		return
	}
	if insert.RowsAffected == 0 {
		thread = Thread{}
		if err := db.Take(&thread, "first_id = ? AND second_id = ?", min(self, account.ID), max(self, account.ID)).Error; err != nil {
			h.storageError(c, err)
			return
		}
	}
	c.JSON(200, gin.H{"id": thread.ID})
}

func (h *server) threads(c *gin.Context) {
	page, err := pageNumber(c)
	if err != nil {
		fail(c, 400, "invalid_page", "Nomor halaman tidak valid.")
		return
	}
	rows := []threadSummary{}
	self := currentAccount(c).ID
	db := h.db.WithContext(c.Request.Context()).Model(&Thread{}).
		Joins("JOIN market_accounts ON market_accounts.id = CASE WHEN market_threads.first_id = ? THEN market_threads.second_id ELSE market_threads.first_id END", self).
		Joins("LEFT JOIN LATERAL (SELECT LEFT(body, 140) AS preview FROM market_messages WHERE thread_id = market_threads.id ORDER BY id DESC LIMIT 1) previous ON true").
		Where("(market_threads.first_id = ? OR market_threads.second_id = ?)", self, self)
	const size = 25
	if err := db.Select("market_threads.id, market_threads.updated_at, market_accounts.id AS other_id, market_accounts.name AS other_name, COALESCE(previous.preview, '') AS preview").
		Order("market_threads.updated_at DESC, market_threads.id DESC").
		Offset((page - 1) * size).Limit(size + 1).Scan(&rows).Error; err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"items": rows[:min(len(rows), size)], "has_more": len(rows) > size})
}

func (h *server) thread(c *gin.Context) (Thread, bool) {
	if !validRecordID(c.Param("id")) {
		fail(c, 404, "thread_not_found", "Percakapan tidak ditemukan.")
		return Thread{}, false
	}
	var record Thread
	self := currentAccount(c).ID
	err := h.db.WithContext(c.Request.Context()).Take(&record, "id = ? AND (first_id = ? OR second_id = ?)", c.Param("id"), self, self).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "thread_not_found", "Percakapan tidak ditemukan.")
	} else if err != nil {
		h.storageError(c, err)
	}
	return record, err == nil
}

func (h *server) messages(c *gin.Context) {
	thread, ok := h.thread(c)
	if !ok {
		return
	}
	self := currentAccount(c).ID
	otherID := thread.FirstID
	if otherID == self {
		otherID = thread.SecondID
	}
	var other person
	db := h.db.WithContext(c.Request.Context())
	if err := db.Model(&Account{}).
		Joins("LEFT JOIN market_follows ON market_follows.followed_id = market_accounts.id AND market_follows.follower_id = ?", self).
		Select("market_accounts.id, market_accounts.name, market_accounts.role, market_follows.followed_id IS NOT NULL AS following").
		Where("market_accounts.id = ?", otherID).
		Take(&other).Error; err != nil {
		h.storageError(c, err)
		return
	}
	result := []Message{}
	query := db.Where("thread_id = ?", thread.ID)
	if value := c.Query("before"); value != "" {
		before, err := strconv.ParseInt(value, 10, 64)
		if err != nil || before < 1 {
			fail(c, 400, "invalid_cursor", "Posisi riwayat chat tidak valid.")
			return
		}
		query = query.Where("id < ?", before)
	}
	const size = 40
	if err := query.Order("id DESC").Limit(size + 1).Find(&result).Error; err != nil {
		h.storageError(c, err)
		return
	}
	more := len(result) > size
	result = result[:min(len(result), size)]
	slices.Reverse(result)
	c.JSON(200, gin.H{"other": other, "items": result, "has_more": more})
}

func (h *server) sendMessage(c *gin.Context) {
	thread, ok := h.thread(c)
	if !ok {
		return
	}
	var input struct {
		ID   string `json:"id"`
		Body string `json:"body"`
	}
	if !readJSON(c, &input, 16*1024) || !jobID.MatchString(input.ID) {
		fail(c, 400, "invalid_message", "Pesan belum valid.")
		return
	}
	input.Body = strings.TrimSpace(input.Body)
	if input.Body == "" || utf8.RuneCountInString(input.Body) > 1500 || strings.ContainsRune(input.Body, 0) {
		fail(c, 422, "invalid_message_body", "Isi pesan hingga 1.500 karakter.")
		return
	}
	user := currentAccount(c).ID
	record := Message{ThreadID: thread.ID, SenderID: user, RequestID: input.ID, Body: input.Body}
	status := 201
	db := h.db.WithContext(c.Request.Context())
	err := db.Transaction(func(tx *gorm.DB) error {
		insert := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "thread_id"}, {Name: "sender_id"}, {Name: "request_id"}}, DoNothing: true,
		}).Create(&record)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			status = 200
			return tx.Take(&record, "thread_id = ? AND sender_id = ? AND request_id = ?", thread.ID, user, input.ID).Error
		}
		return tx.Model(&Thread{}).Where("id = ?", thread.ID).
			UpdateColumn("updated_at", gorm.Expr("GREATEST(updated_at, ?)", record.CreatedAt)).Error
	})
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(status, record)
}
