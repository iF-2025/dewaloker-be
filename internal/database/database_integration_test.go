package database

import (
	"os"
	"testing"

	"github.com/iF-2025/dewaloker-be/internal/config"
)

func TestOpenPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run against a real PostgreSQL instance")
	}
	db, err := Open(config.Config{DatabaseURL: dsn, DBMaxOpen: 2, DBMaxIdle: 1})
	if err != nil {
		t.Fatal("PostgreSQL connection failed")
	}
	connection, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	var result int
	if err := db.Raw("SELECT 1").Scan(&result).Error; err != nil || result != 1 {
		t.Fatalf("query result=%d, error=%v", result, err)
	}
}
