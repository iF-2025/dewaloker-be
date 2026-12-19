package vacancy

import (
	"context"
	"time"

	"gorm.io/gorm"
)

const (
	maxText        = 10_000
	maxPoster      = 5 << 20
	draftStatus    = "draft"
	approvedStatus = "approved"
)

var fieldNames = [...]string{"position", "company", "location", "requirements", "deadline", "application"}

type Fields map[string]string

type Evidence struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

type Issue struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Draft struct {
	ID             string              `gorm:"primaryKey;size:36;index:idx_drafts_updated_order,priority:2,sort:desc" json:"id"`
	IdempotencyKey string              `gorm:"uniqueIndex;size:36;not null" json:"-"`
	InputHash      string              `gorm:"size:64;not null" json:"-"`
	Fields         Fields              `gorm:"serializer:json;type:jsonb;not null" json:"fields"`
	Evidence       map[string]Evidence `gorm:"serializer:json;type:jsonb;not null" json:"evidence"`
	Warnings       []string            `gorm:"serializer:json;type:jsonb;not null" json:"warnings"`
	SourceText     string              `gorm:"not null" json:"source_text"`
	SourceType     string              `gorm:"not null" json:"source_type"`
	SourceName     string              `gorm:"not null" json:"source_name"`
	Poster         []byte              `gorm:"type:bytea" json:"-"`
	Status         string              `gorm:"size:10;not null;index;check:status IN ('draft','approved')" json:"status"`
	Revision       int                 `gorm:"not null" json:"revision"`
	CreatedAt      time.Time           `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time           `gorm:"index:idx_drafts_updated_order,priority:1,sort:desc" json:"updated_at"`
	ApprovedAt     *time.Time          `json:"approved_at"`
}

type Session struct {
	TokenHash string    `gorm:"size:64;primaryKey"`
	Account   string    `gorm:"size:64;not null"`
	ExpiresAt time.Time `gorm:"index;not null"`
}

type Duplicate struct {
	ID         string `json:"id"`
	Position   string `json:"position"`
	Company    string `json:"company"`
	Location   string `json:"location"`
	Status     string `json:"status"`
	Similarity int    `json:"similarity"`
}

type Detail struct {
	*Draft
	Issues     []Issue     `json:"issues"`
	Duplicates []Duplicate `json:"duplicates"`
}

type Extraction struct {
	SourceText string              `json:"source_text"`
	Fields     map[string]Evidence `json:"fields"`
	Warnings   []string            `json:"warnings"`
	Method     string              `json:"method"`
}

type Extractor interface {
	Extract(ctx context.Context, mime string, body []byte) (Extraction, error)
}

// Suggestion is an AI-tidied version of two free-text fields. It is advice only and
// is never written to the draft.
type Suggestion struct {
	Requirements string `json:"requirements"`
	Application  string `json:"application"`
}

// Suggester is optionally implemented by an Extractor that can tidy requirements and
// application text from the source.
type Suggester interface {
	Suggest(ctx context.Context, source string, fields Fields) (Suggestion, error)
}

func Migrate(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(426058)").Error; err != nil {
			return err
		}
		return tx.AutoMigrate(&Draft{}, &Session{})
	})
}

func emptyFields() Fields {
	values := make(Fields, len(fieldNames))
	for _, key := range fieldNames {
		values[key] = ""
	}
	return values
}
