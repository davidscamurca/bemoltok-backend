package main

import (
	"os"
	"strconv"
	"strings"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// EnvConfig holds all environment-derived runtime settings for the BFF server.
type EnvConfig struct {
	Port                      string
	ArtifactsDir              string
	AuthRequired              bool
	AllowedEmailDomain        string
	AdminToken                string
	AdminAllowedOrigins       []string
	AllowLocalhostCORS        bool
	TrustedProxyHops          int
	AllowSelfDeclaredClientID bool
	DirectoryFile             string
	DirectoryHMACSecret       string
	FilterVTEXStock           bool
	UGCBucket                 string
	UGCSignerSA               string
}

// LoadEnvConfig reads process environment variables using the exact runtime defaults.
func LoadEnvConfig() EnvConfig {
	artifactsDir := os.Getenv("ARTIFACTS_DIR")
	if artifactsDir == "" {
		artifactsDir = "/data/artifacts"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	dirPath := os.Getenv("DIRECTORY_FILE")
	if dirPath == "" {
		dirPath = artifactsDir + "/email_cli.hashed.csv"
	}
	allowedOrigins := httpx.ParseAllowedOrigins(os.Getenv("ADMIN_ALLOWED_ORIGINS"))
	if len(allowedOrigins) == 0 {
		allowedOrigins = append([]string(nil), httpx.DefaultAdminAllowedOrigins...)
	}
	trustedProxyHops := httpx.DefaultTrustedProxyHops
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXY_HOPS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			trustedProxyHops = n
		}
	}
	return EnvConfig{
		Port:                      port,
		ArtifactsDir:              artifactsDir,
		AuthRequired:              os.Getenv("AUTH_REQUIRED") == "true",
		AllowedEmailDomain:        os.Getenv("ALLOWED_EMAIL_DOMAIN"),
		AdminToken:                os.Getenv("ADMIN_TOKEN"),
		AdminAllowedOrigins:       allowedOrigins,
		AllowLocalhostCORS:        os.Getenv("ALLOW_LOCALHOST_CORS") == "true",
		TrustedProxyHops:          trustedProxyHops,
		AllowSelfDeclaredClientID: os.Getenv("ALLOW_SELF_DECLARED_CLIENT_ID") == "true",
		DirectoryFile:             dirPath,
		DirectoryHMACSecret:       os.Getenv("DIRECTORY_HMAC_SECRET"),
		FilterVTEXStock:           os.Getenv("FILTER_VTEX_STOCK") != "false",
		UGCBucket:                 httpx.EnvOr("UGC_BUCKET", "bemoltok-dev-ugc"),
		UGCSignerSA:               os.Getenv("UGC_SIGNER_SA"),
	}
}
