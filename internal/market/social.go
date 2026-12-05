package market

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Follow struct {
	FollowerID string `gorm:"size:26;primaryKey"`
	FollowedID string `gorm:"size:26;primaryKey;index"`
	CreatedAt  time.Time
}

func (Follow) TableName() string { return "market_follows" }

type person struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Following bool   `json:"following"`
}

func (h *server) people(c *gin.Context) {
	page, err := pageNumber(c)
	q := strings.TrimSpace(c.Query("q"))
	if err != nil || utf8.RuneCountInString(q) > 100 {
		fail(c, 400, "invalid_filter", "Filter pengguna tidak valid.")
		return
	}
	const size = 24
	id := currentAccount(c).ID
	db := h.db.WithContext(c.Request.Context()).Model(&Account{}).
		Joins("LEFT JOIN market_follows ON market_follows.followed_id = market_accounts.id AND market_follows.follower_id = ?", id).
		Where("market_accounts.id <> ?", id)
	if q != "" {
		db = db.Where("market_accounts.name ILIKE ? ESCAPE '!'", queryPattern(q))
	}
	if c.Query("following") == "1" {
		db = db.Where("market_follows.followed_id IS NOT NULL")
	}
	result := []person{}
	if err := db.Select("market_accounts.id, market_accounts.name, market_accounts.role, market_follows.followed_id IS NOT NULL AS following").
		Order("market_accounts.name ASC, market_accounts.id ASC").Offset((page - 1) * size).Limit(size + 1).Scan(&result).Error; err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"items": result[:min(len(result), size)], "has_more": len(result) > size})
}

func (h *server) target(c *gin.Context) (person, bool) {
	id := c.Param("id")
	if id == currentAccount(c).ID || !validRecordID(id) {
		fail(c, 404, "user_not_found", "Pengguna tidak ditemukan.")
		return person{}, false
	}
	account := person{}
	db := h.db.WithContext(c.Request.Context())
	err := db.Model(&Account{}).Select("id", "name", "role").Where("id = ?", id).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "user_not_found", "Pengguna tidak ditemukan.")
	} else if err != nil {
		h.storageError(c, err)
	}
	return account, err == nil
}

func (h *server) follow(c *gin.Context) {
	account, ok := h.target(c)
	if !ok {
		return
	}
	entry := Follow{FollowerID: currentAccount(c).ID, FollowedID: account.ID}
	if err := h.db.WithContext(c.Request.Context()).Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error; err != nil {
		h.storageError(c, err)
		return
	}
	c.Status(204)
}

func (h *server) unfollow(c *gin.Context) {
	if !validRecordID(c.Param("id")) {
		c.Status(204)
		return
	}
	if err := h.db.WithContext(c.Request.Context()).Delete(&Follow{}, "follower_id = ? AND followed_id = ?", currentAccount(c).ID, c.Param("id")).Error; err != nil {
		h.storageError(c, err)
		return
	}
	c.Status(204)
}
