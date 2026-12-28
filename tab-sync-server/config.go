package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr           string
	DatabaseURL    string
	JWTSecret      []byte
	GoogleClientID string
	GoogleJWKSURL  string
	AllowedEmails  map[string]bool // empty = any verified Google account
	AllowedOrigin  string          // optional CORS origin (extensions with host permissions don't need it)

	S3Endpoint       string // used by the server itself (HEAD/DELETE/bucket creation)
	S3PublicEndpoint string // embedded in presigned URLs handed to clients
	S3Region         string
	S3Bucket         string
	S3AccessKey      string
	S3SecretKey      string

	AccessTTL      time.Duration
	RefreshTTL     time.Duration
	RetentionDays  int
	MaxUploadBytes int64
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadConfig() (*Config, error) {
	var missing, bad []string
	req := func(k string) string {
		v := os.Getenv(k)
		if v == "" {
			missing = append(missing, k)
		}
		return v
	}
	num := func(k string, def int64) int64 {
		v := os.Getenv(k)
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			bad = append(bad, k)
			return def
		}
		return n
	}

	c := &Config{
		Addr:           env("ADDR", ":8080"),
		DatabaseURL:    req("DATABASE_URL"),
		GoogleClientID: req("GOOGLE_CLIENT_ID"),
		GoogleJWKSURL:  env("GOOGLE_JWKS_URL", "https://www.googleapis.com/oauth2/v3/certs"),
		AllowedOrigin:  os.Getenv("ALLOWED_ORIGIN"),
		S3Endpoint:     req("S3_ENDPOINT"),
		S3Region:       env("S3_REGION", "us-east-1"),
		S3Bucket:       env("S3_BUCKET", "tabsync"),
		S3AccessKey:    req("S3_ACCESS_KEY"),
		S3SecretKey:    req("S3_SECRET_KEY"),
		AllowedEmails:  map[string]bool{},
	}
	c.S3PublicEndpoint = env("S3_PUBLIC_ENDPOINT", c.S3Endpoint)
	c.AccessTTL = time.Duration(num("ACCESS_TTL_MINUTES", 15)) * time.Minute
	c.RefreshTTL = time.Duration(num("REFRESH_TTL_DAYS", 30)) * 24 * time.Hour
	c.RetentionDays = int(num("RETENTION_DAYS", 7))
	c.MaxUploadBytes = num("MAX_UPLOAD_MB", 100) * 1024 * 1024

	secret := req("JWT_SECRET")
	if secret != "" && len(secret) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 characters (try: openssl rand -base64 48)")
	}
	c.JWTSecret = []byte(secret)

	for _, e := range strings.Split(os.Getenv("ALLOWED_EMAILS"), ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			c.AllowedEmails[e] = true
		}
	}

	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required env vars: %s", strings.Join(missing, ", "))
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("invalid (must be a positive integer): %s", strings.Join(bad, ", "))
	}
	return c, nil
}