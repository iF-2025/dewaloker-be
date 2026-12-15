package vacancy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var recordID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type handler struct {
	db          *gorm.DB
	extractor   Extractor
	suggestions bool
	log         *slog.Logger
}

type Credentials struct {
	Username     string
	PasswordHash string
	SecureCookie bool
	// Suggestions turns on the optional AI tidy-up endpoint. Off by default.
	Suggestions bool
	Origins     []string
	Logger      *slog.Logger
}

func Register(group *gin.RouterGroup, db *gorm.DB, extractor Extractor, credentials Credentials) {
	log := credentials.Logger
	if log == nil {
		log = slog.Default()
	}
	a := &access{db: db, log: log, user: credentials.Username, secure: credentials.SecureCookie}
	if cost, err := bcrypt.Cost([]byte(credentials.PasswordHash)); err == nil && cost >= 10 && cost <= 14 && a.user != "" {
		a.hash = []byte(credentials.PasswordHash)
		a.account = hashToken(a.user + "\x00" + credentials.PasswordHash)
	}
	_, canSuggest := extractor.(Suggester)
	h := &handler{db: db, extractor: extractor, suggestions: credentials.Suggestions && canSuggest, log: log}
	scoped := group.Group("", trustedMutation(credentials.Origins))
	scoped.POST("/session", a.signIn)
	protected := scoped.Group("", a.require)
	protected.GET("/session", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"username": a.user, "suggestions": h.suggestions})
	})
	protected.DELETE("/session", a.signOut)
	protected.GET("/drafts", h.list)
	protected.POST("/drafts", h.create)
	protected.GET("/drafts/:id", h.get)
	protected.GET("/drafts/:id/poster", h.poster)
	protected.PUT("/drafts/:id", h.edit(false))
	protected.POST("/drafts/:id/approve", h.edit(true))
	protected.POST("/drafts/:id/suggestions", h.suggest)
}

func (h *handler) create(c *gin.Context) {
	key := strings.ToLower(c.GetHeader("X-Idempotency-Key"))
	if !recordID.MatchString(key) {
		fail(c, http.StatusBadRequest, "missing_request_id", "Muat ulang halaman sebelum membuat draf.")
		return
	}
	body, mimeType, sourceName, ok := source(c)
	if !ok {
		return
	}

	db := h.db.WithContext(c.Request.Context())
	inputHash := hashToken(mimeType + "\x00" + string(body))
	var previous Draft
	err := db.Omit("poster").Take(&previous, "idempotency_key = ?", key).Error
	if err == nil {
		if previous.InputHash != inputHash {
			fail(c, http.StatusConflict, "request_conflict", "Materi berbeda dari percobaan sebelumnya. Mulai draf baru.")
			return
		}
		h.respond(c, http.StatusOK, &previous)
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		h.storageError(c, err)
		return
	}

	draft := Draft{
		ID: key, IdempotencyKey: key, InputHash: inputHash,
		Fields: emptyFields(), Evidence: make(map[string]Evidence), Warnings: []string{},
		SourceType: mimeType, SourceName: sourceName, Status: draftStatus, Revision: 1,
	}
	extractionMIME, extractionInput := mimeType, body
	if mimeType == "text/plain" {
		draft.SourceText = string(body)
		extractionMIME = "application/json"
		extractionInput, _ = json.Marshal(map[string]string{"text": draft.SourceText})
	} else {
		draft.Poster = body
	}
	var extraction Extraction
	if h.extractor == nil {
		err = errors.New("no extractor")
	} else {
		extraction, err = h.extractor.Extract(c.Request.Context(), extractionMIME, extractionInput)
	}
	if err == nil {
		err = applyExtraction(&draft, extraction)
	}
	if err != nil {
		if errors.Is(err, ErrMultipleVacancies) {
			fail(c, http.StatusUnprocessableEntity, "multiple_vacancies", "Materi memuat lebih dari satu posisi. Pisahkan menjadi satu materi per lowongan.")
			return
		}
		if errors.Is(err, ErrInvalidPoster) {
			fail(c, http.StatusUnprocessableEntity, "invalid_poster", "Poster tidak terbaca sebagai gambar. Pilih JPG atau PNG yang valid.")
			return
		}
		h.logger(c).Warn("vacancy extraction fell back to manual draft", "error", err)
		draft.Warnings = append(draft.Warnings, "Ekstraksi tidak tersedia. Materi tetap tersimpan dan kolom dapat diisi secara manual.")
	}
	insert := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&draft)
	if insert.Error != nil {
		h.storageError(c, insert.Error)
		return
	}
	status := http.StatusCreated
	if insert.RowsAffected == 0 {
		if err := db.Omit("poster").Take(&draft, "idempotency_key = ?", key).Error; err != nil {
			h.storageError(c, err)
			return
		}
		if draft.InputHash != inputHash {
			fail(c, http.StatusConflict, "request_conflict", "Materi berbeda dari percobaan sebelumnya. Mulai draf baru.")
			return
		}
		status = http.StatusOK
	}
	h.respond(c, status, &draft)
}

var ErrInvalidPoster = errors.New("invalid poster")
var ErrMultipleVacancies = errors.New("multiple vacancies")
var (
	ErrSuggestionsDisabled    = errors.New("suggestions disabled")
	ErrSuggestionsUnavailable = errors.New("suggestions unavailable")
	ErrSuggestionRejected     = errors.New("suggestion rejected")
	ErrSuggestionsBusy        = errors.New("suggestions busy")
)

func applyExtraction(draft *Draft, result Extraction) error {
	text := result.SourceText
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) > maxText ||
		(draft.SourceType == "text/plain" && draft.SourceText != text) ||
		(result.Method != "segment-classifier" && result.Method != "rules-fallback") ||
		len(result.Fields) != len(fieldNames) {
		return errors.New("unexpected extraction")
	}
	values := emptyFields()
	evidence := make(map[string]Evidence, len(fieldNames))
	for _, key := range fieldNames {
		field, exists := result.Fields[key]
		if !exists || (field.Value == "") != (field.Source == "") {
			return errors.New("invalid evidence")
		}
		if field.Value == "" {
			continue
		}
		for _, quote := range strings.Split(field.Source, "\n") {
			if strings.TrimSpace(quote) == "" || !strings.Contains(text, quote) {
				return errors.New("missing source evidence")
			}
		}
		if key != "deadline" {
			for _, value := range strings.Split(field.Value, "\n") {
				if value == "" || !strings.Contains(field.Source, value) {
					return errors.New("unsupported field value")
				}
			}
		} else if !deadlineSupported(field.Value, field.Source) {
			return errors.New("unsupported deadline")
		}
		if utf8.RuneCountInString(field.Value) <= maximumLength[key] {
			values[key], evidence[key] = field.Value, field
		}
	}
	draft.SourceText, draft.Fields, draft.Evidence = text, values, evidence
	if result.Method == "rules-fallback" {
		draft.Warnings = append(draft.Warnings, "Model sementara tidak tersedia. Periksa hasil ekstraksi dasar sebelum menyimpan.")
	}
	return nil
}

func source(c *gin.Context) ([]byte, string, string, bool) {
	mimeType := c.ContentType()
	maximum := int64(maxText * utf8.UTFMax)
	switch mimeType {
	case "text/plain":
	case "image/jpeg", "image/png":
		maximum = maxPoster
	default:
		fail(c, http.StatusUnsupportedMediaType, "unsupported_source", "Gunakan teks, JPG, atau PNG.")
		return nil, "", "", false
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maximum))
	if err != nil {
		var size *http.MaxBytesError
		if errors.As(err, &size) {
			fail(c, http.StatusRequestEntityTooLarge, "source_too_large", "Gunakan teks maksimal 10.000 karakter atau poster maksimal 5 MB.")
		} else {
			fail(c, http.StatusBadRequest, "source_unreadable", "Materi gagal dikirim. Coba lagi.")
		}
		return nil, "", "", false
	}
	if mimeType == "text/plain" {
		if !utf8.Valid(body) || bytes.ContainsRune(body, 0) || utf8.RuneCount(body) > maxText {
			fail(c, http.StatusUnprocessableEntity, "invalid_text", "Gunakan teks UTF-8 dengan maksimal 10.000 karakter.")
			return nil, "", "", false
		}
		body = bytes.TrimSpace(body)
		if len(body) == 0 {
			fail(c, http.StatusUnprocessableEntity, "empty_text", "Tempel teks berisi satu lowongan.")
			return nil, "", "", false
		}
		return body, mimeType, "Teks lowongan", true
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || "image/"+format != mimeType || config.Width <= 0 || config.Height <= 0 || config.Width > 20_000_000/config.Height {
		fail(c, http.StatusUnprocessableEntity, "invalid_poster", "Pilih gambar JPG atau PNG yang valid dengan resolusi maksimal 20 megapiksel.")
		return nil, "", "", false
	}
	name := path.Base(strings.ReplaceAll(c.Query("name"), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	if name == "." || name == "/" || name == "" {
		name = "Poster." + format
	}
	nameRunes := []rune(name)
	return body, mimeType, string(nameRunes[:min(180, len(nameRunes))]), true
}

func (h *handler) list(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	status := c.Query("status")
	if err != nil || page < 1 || page > 1_000_000 || (status != "" && status != draftStatus && status != approvedStatus) {
		fail(c, http.StatusBadRequest, "invalid_filter", "Filter daftar tidak valid.")
		return
	}
	rows := []struct {
		ID         string     `json:"id"`
		Position   string     `json:"position"`
		Company    string     `json:"company"`
		Location   string     `json:"location"`
		Status     string     `json:"status"`
		SourceType string     `json:"source_type"`
		CreatedAt  time.Time  `json:"created_at"`
		UpdatedAt  time.Time  `json:"updated_at"`
		ApprovedAt *time.Time `json:"approved_at"`
	}{}
	const pageSize = 25
	db := h.db.WithContext(c.Request.Context()).Model(&Draft{})
	if status != "" {
		db = db.Where("status = ?", status)
	}
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		fail(c, http.StatusBadRequest, "invalid_filter", "Pencarian maksimal 100 karakter.")
		return
	}
	if query != "" {
		pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(query) + "%"
		db = db.Where("(fields->>'position' ILIKE ? ESCAPE '!' OR fields->>'company' ILIKE ? ESCAPE '!' OR fields->>'location' ILIKE ? ESCAPE '!')", pattern, pattern, pattern)
	}
	err = db.Select("id, fields->>'position' AS position, fields->>'company' AS company, fields->>'location' AS location, status, source_type, created_at, updated_at, approved_at").
		Order("updated_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize + 1).Scan(&rows).Error
	if err != nil {
		h.storageError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows[:min(len(rows), pageSize)], "has_more": len(rows) > pageSize})
}

func (h *handler) get(c *gin.Context) {
	var draft Draft
	if h.find(c, h.db.Omit("poster"), &draft) {
		h.respond(c, http.StatusOK, &draft)
	}
}

func (h *handler) suggest(c *gin.Context) {
	suggester, _ := h.extractor.(Suggester)
	if !h.suggestions || suggester == nil {
		fail(c, http.StatusServiceUnavailable, "suggestions_disabled", "Fitur saran AI dimatikan.")
		return
	}
	var draft Draft
	if !h.find(c, h.db.Omit("poster"), &draft) {
		return
	}
	if draft.Status != draftStatus {
		fail(c, http.StatusConflict, "review_conflict", "Draf yang sudah disetujui tidak dapat diberi saran.")
		return
	}
	if draft.SourceText == "" {
		fail(c, http.StatusUnprocessableEntity, "no_source_text", "Draf ini tidak memiliki teks sumber untuk dirapikan.")
		return
	}
	if strings.TrimSpace(draft.Fields["requirements"]) == "" && strings.TrimSpace(draft.Fields["application"]) == "" {
		fail(c, http.StatusUnprocessableEntity, "nothing_to_tidy", "Isi persyaratan atau cara melamar lebih dulu.")
		return
	}
	suggestion, err := suggester.Suggest(c.Request.Context(), draft.SourceText, draft.Fields)
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"suggestions": suggestion})
	case errors.Is(err, ErrSuggestionsDisabled):
		fail(c, http.StatusServiceUnavailable, "suggestions_disabled", "Fitur saran AI dimatikan.")
	case errors.Is(err, ErrSuggestionRejected):
		fail(c, http.StatusUnprocessableEntity, "suggestion_rejected", "Saran AI tidak sesuai sumber dan dibuang. Lanjutkan dengan isian Anda.")
	case errors.Is(err, ErrSuggestionsBusy):
		fail(c, http.StatusTooManyRequests, "suggestions_busy", "Saran AI sedang diproses. Coba lagi sebentar lagi.")
	default:
		h.logger(c).Warn("vacancy suggestion failed", "error", err)
		fail(c, http.StatusBadGateway, "suggestions_unavailable", "Saran AI belum tersedia. Lanjutkan dengan isian Anda.")
	}
}

func (h *handler) poster(c *gin.Context) {
	var draft Draft
	if !h.find(c, h.db.Select("source_type", "source_name", "poster"), &draft) {
		return
	}
	if len(draft.Poster) == 0 {
		fail(c, http.StatusNotFound, "poster_not_found", "Draf ini tidak memiliki poster.")
		return
	}
	c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": draft.SourceName}))
	c.Data(http.StatusOK, draft.SourceType, draft.Poster)
}

func (h *handler) edit(approve bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Fields   Fields `json:"fields"`
			Revision int    `json:"revision"`
		}
		if !readJSON(c, &input) || input.Fields == nil || input.Revision < 1 {
			fail(c, http.StatusBadRequest, "invalid_draft", "Draf atau versi draf tidak valid.")
			return
		}
		fields, valid := clean(input.Fields)
		if !valid {
			fail(c, http.StatusUnprocessableEntity, "invalid_fields", "Periksa nama kolom dan batas panjang isian.")
			return
		}
		var draft Draft
		if !h.find(c, h.db.Omit("poster"), &draft) {
			return
		}
		if approve && draft.Status == approvedStatus && maps.Equal(draft.Fields, fields) {
			h.respond(c, http.StatusOK, &draft)
			return
		}
		if draft.Status != draftStatus || draft.Revision != input.Revision {
			fail(c, http.StatusConflict, "review_conflict", "Draf berubah sejak dibuka. Muat ulang versi terbaru sebelum melanjutkan.")
			return
		}
		if issues := inspect(fields); approve && len(issues) > 0 {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": gin.H{
				"code": "approval_blocked", "message": "Perbaiki kolom yang ditandai sebelum menyetujui.", "issues": issues,
			}})
			return
		}

		draft.Fields = fields
		draft.Revision++
		draft.UpdatedAt = time.Now().UTC()
		if approve {
			draft.Status, draft.ApprovedAt = approvedStatus, &draft.UpdatedAt
		}
		query := h.db.WithContext(c.Request.Context()).Model(&draft).
			Where("revision = ? AND status = ?", input.Revision, draftStatus).
			Select("fields", "revision", "updated_at", "status", "approved_at").Updates(&draft)
		if query.Error != nil {
			h.storageError(c, query.Error)
			return
		}
		if query.RowsAffected == 0 {
			fail(c, http.StatusConflict, "review_conflict", "Draf berubah di sesi lain. Muat ulang untuk melanjutkan.")
			return
		}
		h.respond(c, http.StatusOK, &draft)
	}
}

func (h *handler) find(c *gin.Context, db *gorm.DB, draft *Draft) bool {
	if !recordID.MatchString(c.Param("id")) {
		fail(c, http.StatusNotFound, "draft_not_found", "Draf tidak ditemukan.")
		return false
	}
	err := db.WithContext(c.Request.Context()).Take(draft, "id = ?", c.Param("id")).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "draft_not_found", "Draf tidak ditemukan.")
	} else if err != nil {
		h.storageError(c, err)
	}
	return err == nil
}

func (h *handler) respond(c *gin.Context, status int, draft *Draft) {
	matches := []Duplicate{}
	if draft.Fields["position"] != "" && draft.Fields["company"] != "" && draft.Fields["location"] != "" {
		var candidates []Draft
		err := h.db.WithContext(c.Request.Context()).Select("id", "fields", "status").
			Where("id <> ? AND length(trim(fields->>'position')) > 0 AND length(trim(fields->>'company')) > 0 AND length(trim(fields->>'location')) > 0", draft.ID).
			FindInBatches(&candidates, 200, func(_ *gorm.DB, _ int) error {
				for _, row := range candidates {
					if score := duplicateScore(draft.Fields, row.Fields); score > 0 {
						matches = append(matches, Duplicate{row.ID, row.Fields["position"], row.Fields["company"], row.Fields["location"], row.Status, score})
					}
				}
				slices.SortFunc(matches, func(a, b Duplicate) int {
					if a.Similarity != b.Similarity {
						return b.Similarity - a.Similarity
					}
					return strings.Compare(a.ID, b.ID)
				})
				matches = matches[:min(5, len(matches))]
				return nil
			}).Error
		if err != nil {
			h.storageError(c, err)
			return
		}
	}
	c.JSON(status, Detail{draft, inspect(draft.Fields), matches})
}

func readJSON(c *gin.Context, target any) bool {
	if c.ContentType() != "application/json" {
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64*1024))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && errors.Is(decoder.Decode(new(any)), io.EOF)
}

func fail(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func requestLogger(log *slog.Logger, c *gin.Context) *slog.Logger {
	if log == nil {
		log = slog.Default()
	}
	if requestID := c.GetString("request_id"); requestID != "" {
		return log.With("request_id", requestID, "method", c.Request.Method, "path", c.Request.URL.Path)
	}
	return log.With("method", c.Request.Method, "path", c.Request.URL.Path)
}

func (h *handler) logger(c *gin.Context) *slog.Logger {
	return requestLogger(h.log, c)
}

func (h *handler) storageError(c *gin.Context, err error) {
	h.logger(c).Error("vacancy storage operation failed", "error", err)
	fail(c, http.StatusServiceUnavailable, "storage_unavailable", "Penyimpanan belum dapat diakses. Coba lagi tanpa menutup halaman.")
}

var months = strings.Fields("januari februari maret april mei juni juli agustus september oktober november desember")

func deadlineSupported(iso, quote string) bool {
	day, err := time.Parse(time.DateOnly, iso)
	if err != nil {
		return false
	}
	lower := strings.ToLower(quote)
	patterns := []string{
		fmt.Sprintf(`%04d-0?%d-0?%d`, day.Year(), day.Month(), day.Day()),
		fmt.Sprintf(`0?%d[/-]0?%d[/-]%04d`, day.Day(), day.Month(), day.Year()),
		fmt.Sprintf(`0?%d\s+%s\s+%04d`, day.Day(), months[day.Month()-1], day.Year()),
	}
	return regexp.MustCompile(`\b(?:` + strings.Join(patterns, "|") + `)\b`).MatchString(lower)
}
