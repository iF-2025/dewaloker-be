package config

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("CORS_ORIGINS", "http://localhost:3000,http://127.0.0.1:3000")
	cfg, err := Load()
	if err != nil || len(cfg.CORSOrigins) != 2 || cfg.HTTPAddr != ":8080" {
		t.Fatalf("config: %+v, %v", cfg, err)
	}
}
func TestSuggestionsAreOffByDefault(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("DATABASE_URL", "")
	cfg, err := Load()
	if err != nil || cfg.Suggestions {
		t.Fatalf("suggestions must default to off: %+v, %v", cfg, err)
	}
	t.Setenv("LLM_ENABLED", "true")
	if cfg, err = Load(); err != nil || !cfg.Suggestions {
		t.Fatalf("LLM_ENABLED=true must switch suggestions on: %+v, %v", cfg, err)
	}
	t.Setenv("LLM_ENABLED", "maybe")
	if _, err = Load(); err == nil {
		t.Fatal("expected config error")
	}
}

func TestRejectInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"wildcard CORS", "CORS_ORIGINS", "*"},
		{"CORS path", "CORS_ORIGINS", "http://localhost:3000/path"},
		{"invalid timeout", "AI_TIMEOUT", "0s"},
		{"unsafe AI URL", "AI_BASE_URL", "file:///etc/passwd"},
		{"invalid pool", "DB_MAX_OPEN_CONNS", "0"},
		{"invalid idle", "DB_MAX_IDLE_CONNS", "99"},
		{"production needs database", "APP_ENV", "production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ENV", "test")
			t.Setenv("DATABASE_URL", "")
			t.Setenv(tc.key, tc.value)
			if _, err := Load(); err == nil {
				t.Fatal("expected config error")
			}
		})
	}
}
