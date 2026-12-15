package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Environment string
	HTTPAddr    string
	DatabaseURL string
	CORSOrigins []string
	AIBaseURL   string
	AITimeout   time.Duration
	DBMaxOpen   int
	DBMaxIdle   int
	AdminUser   string
	AdminHash   string
	Suggestions bool
}

func Load() (Config, error) {
	cfg := Config{
		Environment: value("APP_ENV", "development"),
		HTTPAddr:    value("HTTP_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		AIBaseURL:   value("AI_BASE_URL", "http://localhost:8000"),
		AdminUser:   strings.TrimSpace(os.Getenv("ADMIN_USERNAME")),
		AdminHash:   strings.TrimSpace(os.Getenv("ADMIN_PASSWORD_HASH")),
	}
	suggestions, err := strconv.ParseBool(value("LLM_ENABLED", "false"))
	if err != nil {
		return cfg, fmt.Errorf("LLM_ENABLED must be true or false")
	}
	cfg.Suggestions = suggestions
	for _, origin := range strings.Split(value("CORS_ORIGINS", "http://localhost:3000"), ",") {
		origin = strings.TrimSpace(origin)
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
			return cfg, fmt.Errorf("CORS_ORIGINS must contain explicit http(s) origins")
		}
		cfg.CORSOrigins = append(cfg.CORSOrigins, origin)
	}
	parsed, err := url.Parse(cfg.AIBaseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return cfg, fmt.Errorf("AI_BASE_URL must be an http(s) URL")
	}
	cfg.AIBaseURL = strings.TrimRight(cfg.AIBaseURL, "/")
	cfg.AITimeout, err = time.ParseDuration(value("AI_TIMEOUT", "2s"))
	if err != nil || cfg.AITimeout <= 0 || cfg.AITimeout > 30*time.Second {
		return cfg, fmt.Errorf("AI_TIMEOUT must be positive and at most 30s")
	}
	cfg.DBMaxOpen, err = strconv.Atoi(value("DB_MAX_OPEN_CONNS", "10"))
	if err != nil || cfg.DBMaxOpen < 1 {
		return cfg, fmt.Errorf("DB_MAX_OPEN_CONNS must be positive")
	}
	cfg.DBMaxIdle, err = strconv.Atoi(value("DB_MAX_IDLE_CONNS", "5"))
	if err != nil || cfg.DBMaxIdle < 0 || cfg.DBMaxIdle > cfg.DBMaxOpen {
		return cfg, fmt.Errorf("DB_MAX_IDLE_CONNS must be between zero and DB_MAX_OPEN_CONNS")
	}
	if cfg.Environment != "development" && cfg.Environment != "test" && cfg.Environment != "production" {
		return cfg, fmt.Errorf("APP_ENV must be development, test, or production")
	}
	if cfg.Environment == "production" && cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required in production")
	}
	return cfg, nil
}

func value(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
