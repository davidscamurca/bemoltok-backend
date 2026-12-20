package profile

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/media"
)

// UsersCollection is the Firestore collection holding UserProfile documents.
const UsersCollection = "users"

// ErrNoClientLink means the user has authenticated but not yet linked a Bemol
// ID_CLIENTE, so recommendations cannot be resolved.
var ErrNoClientLink = errors.New("no bemolClientId linked")

// UserProfile is the users/{uid} document. JSON tags drive the /me response;
// firestore tags drive persistence.
type UserProfile struct {
	UID                string    `json:"uid"                    firestore:"uid"`
	Email              string    `json:"email"                  firestore:"email"`
	DisplayName        string    `json:"display_name,omitempty" firestore:"displayName,omitempty"`
	AvatarObject       string    `json:"-"                      firestore:"avatarObject,omitempty"`
	AvatarURL          string    `json:"avatar_url,omitempty"   firestore:"-"`
	BemolClientID      string    `json:"bemol_client_id"        firestore:"bemolClientId"`
	ClientIDVerified   bool      `json:"client_id_verified"     firestore:"clientIdVerified"`
	HasPurchaseHistory bool      `json:"has_purchase_history"   firestore:"-"`
	NeedsOnboarding    bool      `json:"needs_onboarding"       firestore:"-"`
	CreatedAt          time.Time `json:"created_at"             firestore:"createdAt"`
	LastSeenAt         time.Time `json:"last_seen_at"           firestore:"lastSeenAt"`
}

// AuthorDisplayLabel returns a short public display label derived from email.
func AuthorDisplayLabel(email string) string {
	e := strings.TrimSpace(email)
	if e == "" {
		return "Utilizador"
	}
	at := strings.Index(e, "@")
	if at > 0 {
		return e[:at]
	}
	return e
}


type cachedClientLink struct {
	clientID string
	verified bool
}

// AccountStore encapsulates users/{uid} persistence, avatar URL hydration and
// the in-memory uid -> bemolClientId cache.
type AccountStore struct {
	fs            *firestore.Client
	media         *media.Store
	clientIDMu    sync.RWMutex
	clientIDCache map[string]cachedClientLink
}

// NewAccountStore constructs an AccountStore. fs and media may be nil in degraded mode.
func NewAccountStore(fs *firestore.Client, mediaStore *media.Store) *AccountStore {
	return &AccountStore{
		fs:            fs,
		media:         mediaStore,
		clientIDCache: make(map[string]cachedClientLink),
	}
}

// Firestore returns the underlying Firestore client (may be nil in degraded mode).
func (s *AccountStore) Firestore() *firestore.Client {
	if s == nil {
		return nil
	}
	return s.fs
}

// HydrateAvatarURL populates p.AvatarURL with a signed GET URL when available.
func (s *AccountStore) HydrateAvatarURL(p *UserProfile) {
	if p == nil || p.AvatarObject == "" || s == nil || s.media == nil {
		return
	}
	if u, err := s.media.SignedGetURL(p.AvatarObject); err == nil {
		p.AvatarURL = u
	}
}

// GetUserDoc reads users/{uid}. Returns (nil, false, nil) when not found or fs == nil.
func (s *AccountStore) GetUserDoc(ctx context.Context, uid string) (*UserProfile, bool, error) {
	if s == nil || s.fs == nil || uid == "" {
		return nil, false, nil
	}
	snap, err := s.fs.Collection(UsersCollection).Doc(uid).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	var u UserProfile
	if err := snap.DataTo(&u); err != nil {
		return nil, true, err
	}
	u.UID = uid
	return &u, true, nil
}

func (s *AccountStore) UpdateProfile(ctx context.Context, uid string, displayName *string, avatarObject *string) (*UserProfile, error) {
	doc := s.fs.Collection(UsersCollection).Doc(uid)
	updates := map[string]interface{}{
		"lastSeenAt": time.Now().UTC(),
	}
	if displayName != nil {
		updates["displayName"] = *displayName
	}
	if avatarObject != nil {
		updates["avatarObject"] = *avatarObject
	}
	if _, err := doc.Set(ctx, updates, firestore.MergeAll); err != nil {
		return nil, err
	}
	snap, err := doc.Get(ctx)
	if err != nil {
		return nil, err
	}
	var profile UserProfile
	if err := snap.DataTo(&profile); err != nil {
		return nil, err
	}
	profile.UID = uid
	s.HydrateAvatarURL(&profile)
	return &profile, nil
}

// getOrCreateUser loads users/{uid}, creating it on first sign-in and bumping
// lastSeenAt on subsequent calls.
func (s *AccountStore) GetOrCreateUser(ctx context.Context, uid, email string) (*UserProfile, error) {
	doc := s.fs.Collection(UsersCollection).Doc(uid)
	snap, err := doc.Get(ctx)
	now := time.Now().UTC()

	if err != nil {
		if status.Code(err) != codes.NotFound {
			return nil, err
		}
		profile := &UserProfile{
			UID:        uid,
			Email:      email,
			CreatedAt:  now,
			LastSeenAt: now,
		}
		if _, err := doc.Set(ctx, profile); err != nil {
			return nil, err
		}
		return profile, nil
	}

	var profile UserProfile
	if err := snap.DataTo(&profile); err != nil {
		return nil, err
	}
	profile.UID = uid
	if profile.Email == "" {
		profile.Email = email
	}
	profile.LastSeenAt = now
	// Best-effort touch; ignore failure so /me stays fast and resilient.
	_, _ = doc.Set(ctx, map[string]interface{}{
		"lastSeenAt": now,
		"email":      profile.Email,
	}, firestore.MergeAll)

	s.CacheClientLink(uid, profile.BemolClientID, profile.ClientIDVerified)
	return &profile, nil
}

// setClientID links a Bemol ID_CLIENTE to the user. verified marks whether the
// link came from the authoritative directory (future) vs. self-declared (now).
func (s *AccountStore) SetClientID(ctx context.Context, uid, clientID string, verified bool) (*UserProfile, error) {
	doc := s.fs.Collection(UsersCollection).Doc(uid)
	_, err := doc.Set(ctx, map[string]interface{}{
		"bemolClientId":    clientID,
		"clientIdVerified": verified,
	}, firestore.MergeAll)
	if err != nil {
		return nil, err
	}
	s.CacheClientLink(uid, clientID, verified)

	snap, err := doc.Get(ctx)
	if err != nil {
		return nil, err
	}
	var profile UserProfile
	if err := snap.DataTo(&profile); err != nil {
		return nil, err
	}
	profile.UID = uid
	return &profile, nil
}

// ResolveClientID maps a Firebase uid to its linked Bemol ID_CLIENTE, using an
// in-memory cache to avoid a Firestore read on every /recommend call.
// Returns ErrNoClientLink when the user has not linked a client id yet.
func (s *AccountStore) ResolveClientID(ctx context.Context, uid string) (string, error) {
	cid, _, err := s.ResolveClientLink(ctx, uid)
	return cid, err
}

// ResolveClientLink maps a Firebase uid to its linked Bemol ID_CLIENTE and
// whether the link was verified by the authoritative HMAC directory.
func (s *AccountStore) ResolveClientLink(ctx context.Context, uid string) (string, bool, error) {
	s.clientIDMu.RLock()
	entry, ok := s.clientIDCache[uid]
	s.clientIDMu.RUnlock()
	if ok {
		if entry.clientID == "" {
			return "", false, ErrNoClientLink
		}
		return entry.clientID, entry.verified, nil
	}
	if s.fs == nil {
		return "", false, ErrNoClientLink
	}

	snap, err := s.fs.Collection(UsersCollection).Doc(uid).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return "", false, ErrNoClientLink
		}
		return "", false, err
	}
	var profile UserProfile
	if err := snap.DataTo(&profile); err != nil {
		return "", false, err
	}
	s.CacheClientLink(uid, profile.BemolClientID, profile.ClientIDVerified)
	if profile.BemolClientID == "" {
		return "", false, ErrNoClientLink
	}
	return profile.BemolClientID, profile.ClientIDVerified, nil
}

// IsClientIDVerified reports whether uid already holds a directory-verified
// bemolClientId link (checking the in-memory cache first, then Firestore).
func (s *AccountStore) IsClientIDVerified(ctx context.Context, uid string) (bool, error) {
	if s == nil || uid == "" {
		return false, nil
	}
	s.clientIDMu.RLock()
	entry, ok := s.clientIDCache[uid]
	s.clientIDMu.RUnlock()
	if ok {
		return entry.clientID != "" && entry.verified, nil
	}
	u, exists, err := s.GetUserDoc(ctx, uid)
	if err != nil || !exists || u == nil {
		return false, err
	}
	s.CacheClientLink(uid, u.BemolClientID, u.ClientIDVerified)
	return u.BemolClientID != "" && u.ClientIDVerified, nil
}

func (s *AccountStore) CacheClientID(uid, clientID string) {
	s.CacheClientLink(uid, clientID, false)
}

// CacheClientLink stores both the linked clientID and its verification state in memory.
func (s *AccountStore) CacheClientLink(uid, clientID string, verified bool) {
	s.clientIDMu.Lock()
	if s.clientIDCache == nil {
		s.clientIDCache = make(map[string]cachedClientLink)
	}
	s.clientIDCache[uid] = cachedClientLink{clientID: clientID, verified: verified}
	s.clientIDMu.Unlock()
}
