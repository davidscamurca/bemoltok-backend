package main

import (
	"os"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// EnvConfig holds all environment-derived runtime settings for the BFF server.
type EnvConfig struct {
	Port                string
	ArtifactsDir        string
	AuthRequired        bool
	AllowedEmailDomain  string
	AdminToken          string
	DirectoryFile       string
	DirectoryHMACSecret string
	FilterVTEXStock     bool
	UGCBucket           string
	UGCSignerSA         string
}

// LoadEnvConfig reads process environment variables using the exact legacy defaults.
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
	return EnvConfig{
		Port:                port,
		ArtifactsDir:        artifactsDir,
		AuthRequired:        os.Getenv("AUTH_REQUIRED") == "true",
		AllowedEmailDomain:  os.Getenv("ALLOWED_EMAIL_DOMAIN"),
		AdminToken:          os.Getenv("ADMIN_TOKEN"),
		DirectoryFile:       dirPath,
		DirectoryHMACSecret: os.Getenv("DIRECTORY_HMAC_SECRET"),
		FilterVTEXStock:     os.Getenv("FILTER_VTEX_STOCK") != "false",
		UGCBucket:           httpx.EnvOr("UGC_BUCKET", "bemoltok-dev-ugc"),
		UGCSignerSA:         os.Getenv("UGC_SIGNER_SA"),
	}
}
