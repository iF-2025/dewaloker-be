package market

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CandidateProfile struct {
	AccountID string    `gorm:"size:26;primaryKey"`
	Skills    []string  `gorm:"serializer:json;type:jsonb;not null" json:"skills"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (CandidateProfile) TableName() string { return "market_candidate_profiles" }

type Application struct {
	ID            string     `gorm:"size:26;primaryKey" json:"id"`
	JobID         string     `gorm:"size:36;uniqueIndex:market_application_once;not null" json:"job_id"`
	CandidateID   string     `gorm:"size:26;uniqueIndex:market_application_once;index;not null" json:"candidate_id"`
	Shared        bool       `gorm:"not null" json:"shared"`
	MatchedSkills []string   `gorm:"serializer:json;type:jsonb;not null" json:"matched_skills"`
	CreatedAt     time.Time  `gorm:"index" json:"created_at"`
	ReadAt        *time.Time `json:"read_at"`
}

func (Application) TableName() string { return "market_applications" }

type applicationDetail struct {
	Application
	JobTitle      string `json:"job_title"`
	Company       string `json:"company"`
	CandidateName string `json:"candidate_name"`
}

type Recommendation struct {
	Job           Job      `json:"job"`
	MatchedSkills []string `json:"matched_skills"`
}

var skillNames = []string{
	"Python", "JavaScript", "TypeScript", "React", "Node.js", "Golang", "Java", "Git", "Docker", "REST API",
	"testing", "HTML", "CSS", "SQL", "Excel", "Power BI", "Tableau", "statistik", "data analysis",
	"machine learning", "pandas", "dashboard", "analisis data", "Microsoft Office", "administrasi",
	"pengarsipan", "inventori", "pencatatan", "data entry", "logistik", "operasional", "pengadaan",
	"Figma", "Canva", "Photoshop", "Illustrator", "UI/UX", "desain grafis", "copywriting", "video editing",
	"Adobe Premiere", "portofolio", "digital marketing", "SEO", "CRM", "Google Ads", "Meta Ads", "penjualan",
	"pemasaran", "social media", "sales", "lead generation", "customer service", "layanan pelanggan",
	"helpdesk", "Zendesk", "komunikasi", "penanganan keluhan", "reservasi", "hospitality", "kasir",
	"akuntansi", "pembukuan", "rekonsiliasi", "perpajakan", "audit", "SAP", "laporan keuangan", "accounting",
	"rekrutmen", "HRIS", "sumber daya manusia", "Human Resources", "payroll", "onboarding",
	"talent acquisition", "administrasi karyawan",
}

var skillPatterns = buildSkillPatterns()

func buildSkillPatterns() map[string]*regexp.Regexp {
	aliases := map[string][]string{
		"Node.js": {"nodejs", "node js"}, "Golang": {"go language", "bahasa go"},
		"data analysis": {"analisis data"}, "analisis data": {"data analysis"},
		"customer service": {"layanan pelanggan"}, "layanan pelanggan": {"customer service"},
		"Human Resources": {"sumber daya manusia"}, "sumber daya manusia": {"human resources"},
		"UI/UX": {"UI UX", "UX/UI"}, "accounting": {"akuntansi"}, "akuntansi": {"accounting"},
	}
	patterns := make(map[string]*regexp.Regexp, len(skillNames))
	for _, skill := range skillNames {
		options := []string{regexp.QuoteMeta(skill)}
		for _, alias := range aliases[skill] {
			options = append(options, regexp.QuoteMeta(alias))
		}
		patterns[skill] = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])(?:` + strings.Join(options, "|") + `)($|[^\p{L}\p{N}_])`)
	}
	return patterns
}

func normalizedSkills(input []string) []string {
	provided := make(map[string]bool, len(input))
	for _, skill := range input {
		provided[strings.ToLower(strings.TrimSpace(skill))] = true
	}
	result := []string{}
	for _, skill := range skillNames {
		if provided[strings.ToLower(skill)] {
			result = append(result, skill)
		}
	}
	for _, pair := range [][2]string{
		{"data analysis", "analisis data"}, {"customer service", "layanan pelanggan"},
		{"Human Resources", "sumber daya manusia"}, {"accounting", "akuntansi"},
	} {
		if slices.Contains(result, pair[0]) && slices.Contains(result, pair[1]) {
			result = slices.DeleteFunc(result, func(skill string) bool { return skill == pair[0] })
		}
	}
	return result
}

func matchedSkills(skills []string, job Job) []string {
	context := job.Title + "\n" + job.Requirements
	matched := []string{}
	for _, skill := range skills {
		if pattern := skillPatterns[skill]; pattern != nil && pattern.MatchString(context) {
			matched = append(matched, skill)
		}
	}
	return matched
}

func (h *server) recommendations(c *gin.Context, skills []string) ([]Recommendation, error) {
	best := []Recommendation{}
	if len(skills) == 0 {
		return best, nil
	}
	rows := []Job{}
	query := h.publicQuery(c)
	err := query.FindInBatches(&rows, 100, func(_ *gorm.DB, _ int) error {
		for _, job := range rows {
			if match := matchedSkills(skills, job); len(match) > 0 {
				best = append(best, Recommendation{Job: job, MatchedSkills: match})
			}
		}
		sort.Slice(best, func(i, j int) bool {
			left, right := best[i], best[j]
			if len(left.MatchedSkills) != len(right.MatchedSkills) {
				return len(left.MatchedSkills) > len(right.MatchedSkills)
			}
			if left.Job.PublishedAt != nil && right.Job.PublishedAt != nil &&
				!left.Job.PublishedAt.Equal(*right.Job.PublishedAt) {
				return left.Job.PublishedAt.After(*right.Job.PublishedAt)
			}
			return left.Job.ID < right.Job.ID
		})
		best = best[:min(len(best), 9)]
		return nil
	}).Error
	return best, err
}

func (h *server) finishReview(c *gin.Context, result json.RawMessage) {
	var content map[string]json.RawMessage
	var skills []string
	if err := json.Unmarshal(result, &content); err != nil || content == nil ||
		json.Unmarshal(content["skills"], &skills) != nil {
		fail(c, 503, "cv_review_unavailable", "Hasil analisis belum tersedia. Coba lagi sebentar.")
		return
	}
	recommendations, err := h.recommendations(c, normalizedSkills(skills))
	if err != nil {
		h.logger(c).Warn("recommendations lookup failed", "error", err)
		content["recommendations_available"] = json.RawMessage("false")
		recommendations = []Recommendation{}
	} else {
		content["recommendations_available"] = json.RawMessage("true")
	}
	data, err := json.Marshal(recommendations)
	if err != nil {
		h.storageError(c, err)
		return
	}
	content["recommendations"] = data
	c.JSON(200, content)
}

func (h *server) skillProfile(c *gin.Context) (CandidateProfile, error) {
	profile := CandidateProfile{Skills: []string{}}
	err := h.db.WithContext(c.Request.Context()).Take(&profile, "account_id = ?", currentAccount(c).ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return profile, nil
	}
	return profile, err
}

func (h *server) saveSkills(c *gin.Context) {
	var input struct {
		Skills []string `json:"skills"`
	}
	if !readJSON(c, &input, 8192) || input.Skills == nil || len(input.Skills) > 100 {
		fail(c, 400, "invalid_skills", "Data keterampilan belum valid.")
		return
	}
	profile := CandidateProfile{
		AccountID: currentAccount(c).ID, Skills: normalizedSkills(input.Skills), UpdatedAt: time.Now().UTC(),
	}
	err := h.db.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"skills", "updated_at"}),
	}).Create(&profile).Error
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"skills": profile.Skills})
}

func (h *server) candidateDashboard(c *gin.Context) {
	page, err := pageNumber(c)
	if err != nil {
		fail(c, 400, "invalid_page", "Nomor halaman tidak valid.")
		return
	}
	profile, err := h.skillProfile(c)
	if err != nil {
		h.storageError(c, err)
		return
	}
	recommendations, err := h.recommendations(c, profile.Skills)
	if err != nil {
		h.storageError(c, err)
		return
	}
	items, more, err := pageApplications(h.applicationQuery(c).Where("market_applications.candidate_id = ?", currentAccount(c).ID), page)
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"skills": profile.Skills, "recommendations": recommendations, "items": items, "has_more": more})
}

func (h *server) myApplication(c *gin.Context) {
	if !jobID.MatchString(c.Param("id")) {
		c.JSON(200, nil)
		return
	}
	var result Application
	err := h.db.WithContext(c.Request.Context()).Take(&result, "job_id = ? AND candidate_id = ?", c.Param("id"), currentAccount(c).ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(200, nil)
	} else if err != nil {
		h.storageError(c, err)
	} else {
		c.JSON(200, result)
	}
}

func (h *server) apply(c *gin.Context) {
	var input struct {
		ShareSkills bool `json:"share_skills"`
	}
	if !readJSON(c, &input, 1024) || !jobID.MatchString(c.Param("id")) {
		fail(c, 400, "invalid_application", "Permintaan lamaran tidak valid.")
		return
	}
	var existing Application
	db := h.db.WithContext(c.Request.Context())
	id, user := c.Param("id"), currentAccount(c).ID
	err := db.Take(&existing, "job_id = ? AND candidate_id = ?", id, user).Error
	if err == nil {
		c.JSON(200, existing)
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		h.storageError(c, err)
		return
	}
	var profile CandidateProfile
	if input.ShareSkills {
		profile, err = h.skillProfile(c)
		if err != nil {
			h.storageError(c, err)
			return
		}
	}
	result := Application{ID: newID(), JobID: id, CandidateID: user, Shared: input.ShareSkills}
	status := 201
	err = db.Transaction(func(tx *gorm.DB) error {
		var job Job
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Take(&job, "id = ? AND status = ? AND (deadline = '' OR deadline >= ?)", id, "published", today()).Error; err != nil {
			return err
		}
		result.MatchedSkills = matchedSkills(profile.Skills, job)
		insert := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "job_id"}, {Name: "candidate_id"}}, DoNothing: true,
		}).Create(&result)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			status = 200
			return tx.Take(&result, "job_id = ? AND candidate_id = ?", id, user).Error
		}
		return nil
	})
	if h.jobError(c, err) {
		return
	}
	c.JSON(status, result)
}

func (h *server) applicationQuery(c *gin.Context) *gorm.DB {
	return h.db.WithContext(c.Request.Context()).Model(&Application{}).
		Joins("JOIN market_jobs ON market_jobs.id = market_applications.job_id").
		Joins("JOIN market_accounts ON market_accounts.id = market_applications.candidate_id")
}

func pageApplications(db *gorm.DB, page int) ([]applicationDetail, bool, error) {
	const limit = 25
	items := []applicationDetail{}
	err := db.Select("market_applications.*, market_jobs.title AS job_title, market_jobs.company, market_accounts.name AS candidate_name").
		Order("market_applications.created_at DESC, market_applications.id DESC").
		Limit(limit + 1).Offset((page - 1) * limit).Scan(&items).Error
	return items[:min(len(items), limit)], len(items) > limit, err
}

func pageNumber(c *gin.Context) (int, error) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 10_000 {
		return 0, errors.New("invalid page")
	}
	return page, nil
}

func (h *server) hrApplications(c *gin.Context) {
	page, err := pageNumber(c)
	if err != nil {
		fail(c, 400, "invalid_page", "Nomor halaman tidak valid.")
		return
	}
	db := h.applicationQuery(c).Where("market_jobs.owner_id = ?", currentAccount(c).ID)
	matchesOnly := c.Query("matched") == "1"
	if matchesOnly {
		db = db.Where("jsonb_array_length(market_applications.matched_skills) > 0")
	}
	var unreadMatches int64
	if err := h.db.WithContext(c.Request.Context()).Model(&Application{}).
		Joins("JOIN market_jobs ON market_jobs.id = market_applications.job_id").
		Where("market_jobs.owner_id = ? AND market_applications.read_at IS NULL AND jsonb_array_length(market_applications.matched_skills) > 0",
			currentAccount(c).ID).Count(&unreadMatches).Error; err != nil {
		h.storageError(c, err)
		return
	}
	items, more, err := pageApplications(db, page)
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(200, gin.H{"items": items, "has_more": more, "unread_matches": unreadMatches})
}

func (h *server) readApplication(c *gin.Context) {
	if !validRecordID(c.Param("id")) {
		fail(c, 404, "application_not_found", "Lamaran tidak ditemukan.")
		return
	}
	db := h.db.WithContext(c.Request.Context())
	jobIDs := db.Model(&Job{}).Select("id").Where("owner_id = ?", currentAccount(c).ID)
	result := db.Model(&Application{}).Where("id = ? AND job_id IN (?)", c.Param("id"), jobIDs).
		UpdateColumn("read_at", gorm.Expr("COALESCE(read_at, ?)", time.Now().UTC()))
	if result.Error != nil {
		h.storageError(c, result.Error)
	} else if result.RowsAffected == 0 {
		fail(c, 404, "application_not_found", "Lamaran tidak ditemukan.")
	} else {
		c.Status(204)
	}
}
