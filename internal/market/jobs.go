package market

import (
	"errors"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var jobID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var jakarta = time.FixedZone("WIB", 7*60*60)

type JobFields struct {
	Title        string   `gorm:"size:160;not null" json:"title"`
	Company      string   `gorm:"size:160;not null" json:"company"`
	Location     string   `gorm:"size:180;not null" json:"location"`
	Kind         string   `gorm:"size:20;not null" json:"kind"`
	Requirements string   `gorm:"not null" json:"requirements"`
	Application  string   `gorm:"size:1500;not null" json:"application"`
	Deadline     string   `gorm:"size:10;not null" json:"deadline"`
	Latitude     *float64 `json:"latitude"`
	Longitude    *float64 `json:"longitude"`
}

type Job struct {
	ID      string `gorm:"size:36;primaryKey;index:idx_market_jobs_public_order,priority:3,sort:desc;index:idx_market_jobs_owner_order,priority:3,sort:desc" json:"id"`
	OwnerID string `gorm:"size:26;index;index:idx_market_jobs_owner_order,priority:1;not null" json:"-"`
	JobFields
	Status      string     `gorm:"size:10;index;index:idx_market_jobs_public_order,priority:1;not null;check:market_job_status,status IN ('draft','published')" json:"status"`
	Revision    int        `gorm:"not null" json:"revision"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `gorm:"index:idx_market_jobs_owner_order,priority:2,sort:desc" json:"updated_at"`
	PublishedAt *time.Time `gorm:"index;index:idx_market_jobs_public_order,priority:2,sort:desc" json:"published_at"`
}

func (Job) TableName() string { return "market_jobs" }

type jobInput struct {
	JobFields
	ID       string `json:"id"`
	Status   string `json:"status"`
	Revision int    `json:"revision"`
}

func validKind(kind string) bool {
	switch kind {
	case "full-time", "part-time", "contract", "internship", "freelance":
		return true
	}
	return false
}

func today() string { return time.Now().In(jakarta).Format(time.DateOnly) }

func validateJob(input *jobInput) string {
	if input.Status != "draft" && input.Status != "published" {
		return "Pilih status draf atau terbit."
	}
	for _, entry := range []struct {
		value *string
		max   int
	}{
		{&input.Title, 160}, {&input.Company, 160}, {&input.Location, 180},
		{&input.Requirements, 6000}, {&input.Application, 1500}, {&input.Deadline, 10},
	} {
		*entry.value = strings.TrimSpace(*entry.value)
		if utf8.RuneCountInString(*entry.value) > entry.max || strings.ContainsRune(*entry.value, 0) {
			return "Periksa batas panjang dan karakter pada isian."
		}
	}
	if input.Title == "" || input.Company == "" || !validKind(input.Kind) {
		return "Isi posisi, perusahaan, dan jenis pekerjaan."
	}
	if (input.Latitude == nil) != (input.Longitude == nil) {
		return "Isi pasangan lintang dan bujur, atau tandai lokasi di peta."
	}
	if input.Latitude != nil {
		lat, lng := *input.Latitude, *input.Longitude
		if math.IsNaN(lat) || math.IsNaN(lng) || lat < -85 || lat > 85 || lng < -180 || lng > 180 {
			return "Titik lokasi di luar jangkauan peta."
		}
	}
	if input.Deadline != "" {
		if day, err := time.Parse(time.DateOnly, input.Deadline); err != nil || day.Format(time.DateOnly) != input.Deadline || day.Year() < 1900 {
			return "Masukkan tenggat yang valid."
		}
	}
	if input.Application != "" {
		dest, err := url.Parse(input.Application)
		address, mailErr := mail.ParseAddress(input.Application)
		web := err == nil && (dest.Scheme == "http" || dest.Scheme == "https") && dest.Hostname() != "" && dest.User == nil
		email := mailErr == nil && address.Address == input.Application
		if !web && !email {
			return "Gunakan tautan HTTP/HTTPS atau alamat email untuk lamaran."
		}
	}
	if input.Status == "published" {
		if input.Location == "" || input.Latitude == nil || input.Requirements == "" || input.Application == "" {
			return "Isi lokasi, pin, rincian pekerjaan, serta tujuan lamaran sebelum menerbitkan."
		}
		if input.Deadline != "" && input.Deadline < today() {
			return "Tenggat penerbitan tidak boleh sudah lewat."
		}
	}
	return ""
}

func (h *server) publicJobs(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	search, city, kind := strings.TrimSpace(c.Query("q")), strings.TrimSpace(c.Query("location")), c.Query("kind")
	if err != nil || page < 1 || page > 10_000 || utf8.RuneCountInString(search) > 100 || utf8.RuneCountInString(city) > 100 ||
		(kind != "" && !validKind(kind)) {
		fail(c, 400, "invalid_filter", "Filter pencarian tidak valid.")
		return
	}
	db := h.publicQuery(c)
	if search != "" {
		pattern := queryPattern(search)
		db = db.Where("(title ILIKE ? ESCAPE '!' OR company ILIKE ? ESCAPE '!' OR location ILIKE ? ESCAPE '!')", pattern, pattern, pattern)
	}
	if city != "" {
		db = db.Where("location ILIKE ? ESCAPE '!'", queryPattern(city))
	}
	if kind != "" {
		db = db.Where("kind = ?", kind)
	}
	limit := 24
	if c.Query("map") == "1" {
		limit = 100
		db = db.Where("latitude IS NOT NULL AND longitude IS NOT NULL")
	}
	var rows = []Job{}
	err = db.Order("published_at DESC, id DESC").Limit(limit + 1).Offset((page - 1) * limit).Find(&rows).Error
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"items": rows[:min(len(rows), limit)], "has_more": len(rows) > limit})
}

func queryPattern(text string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(text) + "%"
}

func (h *server) publicQuery(c *gin.Context) *gorm.DB {
	return h.db.WithContext(c.Request.Context()).Model(&Job{}).
		Where("status = ? AND (deadline = '' OR deadline >= ?)", "published", today())
}

func (h *server) publicJob(c *gin.Context) {
	if !jobID.MatchString(c.Param("id")) {
		fail(c, 404, "job_not_found", "Lowongan tidak ditemukan.")
		return
	}
	var result Job
	err := h.publicQuery(c).Take(&result, "id = ?", c.Param("id")).Error
	if h.jobError(c, err) {
		return
	}
	c.JSON(200, result)
}

func (h *server) ownJobs(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 10_000 {
		fail(c, 400, "invalid_page", "Nomor halaman tidak valid.")
		return
	}
	const size = 25
	rows := []Job{}
	if err := h.db.WithContext(c.Request.Context()).Where("owner_id = ?", currentAccount(c).ID).
		Order("updated_at DESC, id DESC").Limit(size + 1).Offset((page - 1) * size).Find(&rows).Error; err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"items": rows[:min(len(rows), size)], "has_more": len(rows) > size})
}

func (h *server) createJob(c *gin.Context) {
	var input jobInput
	if !readJSON(c, &input, 64*1024) || !jobID.MatchString(input.ID) {
		fail(c, 400, "invalid_job", "Permintaan lowongan tidak valid.")
		return
	}
	if message := validateJob(&input); message != "" {
		fail(c, 422, "invalid_job_fields", message)
		return
	}
	owner := currentAccount(c).ID
	result := Job{ID: input.ID, OwnerID: owner, JobFields: input.JobFields, Status: input.Status, Revision: 1}
	if input.Status == "published" {
		now := time.Now().UTC()
		result.PublishedAt = &now
	}
	db := h.db.WithContext(c.Request.Context())
	insert := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&result)
	if insert.Error != nil {
		h.storageError(c, insert.Error)
		return
	}
	if insert.RowsAffected == 0 {
		if h.jobError(c, db.Take(&result, "id = ? AND owner_id = ?", input.ID, owner).Error) {
			return
		}
		c.JSON(200, result)
		return
	}
	c.JSON(201, result)
}

func (h *server) updateJob(c *gin.Context) {
	var input jobInput
	if !readJSON(c, &input, 64*1024) || input.Revision < 1 || (input.ID != "" && input.ID != c.Param("id")) {
		fail(c, 400, "invalid_job", "Permintaan perubahan lowongan tidak valid.")
		return
	}
	if message := validateJob(&input); message != "" {
		fail(c, 422, "invalid_job_fields", message)
		return
	}
	if !jobID.MatchString(c.Param("id")) {
		fail(c, 404, "job_not_found", "Lowongan tidak ditemukan.")
		return
	}
	owner := currentAccount(c).ID
	db := h.db.WithContext(c.Request.Context())
	var result Job
	if h.jobError(c, db.Take(&result, "id = ? AND owner_id = ?", c.Param("id"), owner).Error) {
		return
	}
	if result.Revision != input.Revision {
		fail(c, 409, "revision_conflict", "Lowongan sudah berubah. Muat ulang daftar, lalu buka versi terbaru.")
		return
	}
	if input.Status == "draft" {
		result.PublishedAt = nil
	} else if result.Status != "published" {
		now := time.Now().UTC()
		result.PublishedAt = &now
	}
	result.JobFields, result.Status, result.Revision = input.JobFields, input.Status, result.Revision+1
	write := db.Model(&result).Where("owner_id = ? AND revision = ?", owner, input.Revision).
		Select("*").Omit("id", "owner_id", "created_at").Updates(&result)
	if write.Error != nil {
		h.storageError(c, write.Error)
		return
	}
	if write.RowsAffected == 0 {
		fail(c, 409, "revision_conflict", "Lowongan sudah berubah. Muat ulang daftar, lalu buka versi terbaru.")
		return
	}
	c.JSON(200, result)
}

func (h *server) jobError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "job_not_found", "Lowongan tidak ditemukan.")
	} else {
		h.storageError(c, err)
	}
	return true
}
