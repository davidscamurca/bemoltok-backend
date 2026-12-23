package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// ctxKey is a private type for context keys to avoid collisions.
type ctxKey string

const (
	uidKey   ctxKey = "uid"
	emailKey ctxKey = "email"
)

// WithIdentity returns a derived context carrying uid and email.
func WithIdentity(ctx context.Context, uid, email string) context.Context {
	ctx = context.WithValue(ctx, uidKey, uid)
	return context.WithValue(ctx, emailKey, email)
}

// UIDFromContext returns the authenticated Firebase uid stored in ctx.
func UIDFromContext(ctx context.Context) (string, bool) {
	uid, ok := ctx.Value(uidKey).(string)
	return uid, ok && uid != ""
}

// EmailFromContext returns the authenticated email stored in ctx, if any.
func EmailFromContext(ctx context.Context) string {
	email, _ := ctx.Value(emailKey).(string)
	return email
}

// EmailInDomain reports whether email belongs to domain (case-insensitive).
// An empty domain disables the check (handled by the caller).
func EmailInDomain(email, domain string) bool {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	return strings.EqualFold(email[at+1:], domain)
}

// HmacEmail returns the lookup key for an email, applying the same
// normalization (lower + trim) the offline hashdir tool uses.
func HmacEmail(secret, email string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(mac.Sum(nil))
}
