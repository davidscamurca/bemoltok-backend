package social

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/media"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/httpx"
	"context"
)

// ── UGC (user-generated posts) ────────────────────────────────────────────────
//
// A logged-in user posts EITHER 3–5 photos OR a single video (up to 2 min, from
// the device gallery). A product_id is mandatory: the app uses it to resolve the
// "go to store" link via VTEX (the backend does not resolve the URL — it only
// requires the id to be present and carries it on the post).
//
// Media never flows through Cloud Run. The flow is:
//   1. POST /posts            → validate, create the post doc (awaiting_upload),
//                               return one V4 signed PUT URL per file.
//   2. (app) PUT each file    → straight to the UGC bucket via the signed URL.
//   3. POST /posts/{id}/complete → backend verifies the objects exist, enforces
//                               type/size caps, flips the post to published.
//
// Reads (GET /posts) return short-lived signed GET URLs for display.
//
// TODO(moderation): posts publish immediately (status=published). When moderation
// is added, /complete should set status=pending_review and a reviewer/automated
// step promotes to approved before the post is eligible for any feed.

const (
	PostsCollection = "posts"

	minPhotos = 3
	maxPhotos = 5

	maxPhotoBytes = 10 << 20  // 10 MiB per photo
	maxVideoBytes = 100 << 20 // 100 MiB for the video

	// maxCaptionRunes is the public caption limit (UTF-8 runes, not bytes).
	maxCaptionRunes = 500

	// maxVideoSeconds is the gallery video limit. It is enforced by the app
	// (the backend cannot cheaply probe duration); kept here for documentation.
	maxVideoSeconds = 120

	uploadURLTTL = media.UploadURLTTL
	viewURLTTL   = media.ViewURLTTL

	PostStatusAwaiting  = "awaiting_upload"
	PostStatusPublished = "published"
	PostStatusHidden    = "hidden"

	PostTypePhotos = "photos"
	PostTypeVideo  = "video"
)

// allowedPhotoTypes / allowedVideoTypes map an accepted MIME type to the file
// extension used for the object name. Gallery exports on iOS/Android fall into
// these types (HEIC is transcoded to JPEG by the picker on the app side).
var (
	allowedPhotoTypes = map[string]string{
		"image/jpeg": "jpg",
		"image/png":  "png",
	}
	allowedVideoTypes = map[string]string{
		"video/mp4":       "mp4",
		"video/quicktime": "mov",
	}
)

// ugcService holds everything the /posts endpoints need. It is nil when the
// UGC bucket or the URL signer could not be initialized, which disables /posts.
// Service provides product social interactions, UGC posts and public profiles.
type Service struct {
	fs                   *firestore.Client
	media                *media.Store
	accounts             *profile.AccountStore
	authSvc              *auth.Service
	commentStoreOverride CommentStore
}

// NewService constructs a social Service. fs and mediaStore may be nil in degraded mode.
func NewService(fs *firestore.Client, mediaStore *media.Store, accounts *profile.AccountStore, authSvc *auth.Service) *Service {
	if authSvc == nil {
		authSvc = auth.NewService(nil, nil, nil, auth.Config{})
	}
	return &Service{
		fs:       fs,
		media:    mediaStore,
		accounts: accounts,
		authSvc:  authSvc,
	}
}

// SetCommentStoreOverride sets an in-memory CommentStore (used by tests).
func (s *Service) SetCommentStoreOverride(store CommentStore) {
	s.commentStoreOverride = store
}

// UGCEnabled reports whether Firestore and GCS media signing are both configured.
func (s *Service) UGCEnabled() bool {
	return s != nil && s.fs != nil && s.media != nil
}

// ListPublishedPosts returns up to limit published posts for feed eligibility checks.
func (s *Service) ListPublishedPosts(ctx context.Context, limit int) ([]PostDoc, error) {
	if !s.UGCEnabled() {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	iter := s.fs.Collection(PostsCollection).
		Where("status", "==", PostStatusPublished).
		Limit(limit).
		Documents(ctx)
	docs, err := iter.GetAll()
	if err != nil {
		return nil, err
	}
	out := make([]PostDoc, 0, len(docs))
	for _, d := range docs {
		var p PostDoc
		if err := d.DataTo(&p); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// SignedMediaURLs resolves all media URLs for p (direct HTTPS for mocks, GCS signed GET otherwise).
func (s *Service) SignedMediaURLs(p PostDoc) []string {
	urls := make([]string, 0, len(p.Media))
	for _, m := range p.Media {
		if u, err := s.ResolvePostMediaURL(p, m.Object); err == nil {
			urls = append(urls, u)
		}
	}
	return urls
}

// ResolvePostMediaURL returns direct HTTPS URLs for mock posts, and signs
// GCS object paths for real collaborator uploads.
func (s *Service) ResolvePostMediaURL(p PostDoc, object string) (string, error) {
	if p.IsMock && (strings.HasPrefix(object, "https://") || strings.HasPrefix(object, "http://")) {
		return object, nil
	}
	return s.media.SignedGetURL(object)
}

// ── Firestore model ───────────────────────────────────────────────────────────

type PostMedia struct {
	Object      string `firestore:"object"       json:"object"`
	ContentType string `firestore:"content_type" json:"content_type"`
	Size        int64  `firestore:"size"         json:"size,omitempty"`
}

type PostDoc struct {
	ID          string      `firestore:"id"                     json:"id"`
	UID         string      `firestore:"uid"                    json:"-"`
	ProductID   string      `firestore:"product_id"             json:"product_id"`
	Type        string      `firestore:"type"                   json:"type"`
	Caption     string      `firestore:"caption,omitempty"      json:"caption,omitempty"`
	Media       []PostMedia `firestore:"media"                  json:"media"`
	Status      string      `firestore:"status"                 json:"status"`
	CreatedAt   time.Time   `firestore:"created_at"             json:"created_at"`
	PublishedAt *time.Time  `firestore:"published_at,omitempty" json:"published_at,omitempty"`
	AuthorLabel string      `firestore:"author_label,omitempty" json:"author_label,omitempty"`
	LikeCount   int         `firestore:"like_count" json:"like_count"`
	IsMock      bool        `firestore:"is_mock,omitempty"      json:"is_mock,omitempty"`

	// Moderation schema (beta publishes immediately; fields reserved for future use).
	ReportedCount    int        `firestore:"reported_count,omitempty"    json:"reported_count,omitempty"`
	ModerationReason string     `firestore:"moderation_reason,omitempty" json:"moderation_reason,omitempty"`
	ModeratedAt      *time.Time `firestore:"moderated_at,omitempty"       json:"moderated_at,omitempty"`
	ModeratedBy      string     `firestore:"moderated_by,omitempty"       json:"moderated_by,omitempty"`
}

// ── Request / response types ──────────────────────────────────────────────────

type postItemInput struct {
	ContentType string `json:"content_type"`
}

type createPostRequest struct {
	ProductID string          `json:"product_id"`
	Type      string          `json:"type"`
	Caption   string          `json:"caption"`
	Items     []postItemInput `json:"items"`
}

type uploadTarget struct {
	Object      string            `json:"object"`
	ContentType string            `json:"content_type"`
	Method      string            `json:"method"`
	UploadURL   string            `json:"upload_url"`
	Headers     map[string]string `json:"headers"`
	MaxBytes    int64             `json:"max_bytes"`
}

type createPostResponse struct {
	PostID         string         `json:"post_id"`
	Status         string         `json:"status"`
	UploadExpires  string         `json:"upload_expires_at"`
	MaxVideoSecond int            `json:"max_video_seconds,omitempty"`
	Uploads        []uploadTarget `json:"uploads"`
}

type postView struct {
	PostDoc
	MediaURLs []string `json:"media_urls"`
	LikedByMe bool     `json:"liked_by_me,omitempty"`
}

// ── Routing ───────────────────────────────────────────────────────────────────

// handlePosts serves POST /posts (create/init) and GET /posts (list own posts).
func (s *Service) HandlePosts(w http.ResponseWriter, r *http.Request) {
	if !s.UGCEnabled() {
		httpx.WriteJSON(w, 503, map[string]string{"error": "posts not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.createPost(w, r, uid)
	case http.MethodGet:
		s.listPosts(w, r, uid)
	default:
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

// HandlePostsSub serves:
//   GET  /posts/{id}
//   POST /posts/{id}/complete
//   PUT|DELETE /posts/{id}/like
//   GET|POST /posts/{id}/comments
//   PUT|DELETE /posts/{id}/comments/{commentId}/like
func (s *Service) HandlePostsSub(w http.ResponseWriter, r *http.Request) {
	if !s.UGCEnabled() {
		httpx.WriteJSON(w, 503, map[string]string{"error": "posts not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/posts/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		httpx.WriteJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	postID := parts[0]

	if len(parts) >= 4 && parts[1] == "comments" && parts[3] == "like" {
		s.handlePostCommentLike(w, r, postID, parts[2], uid)
		return
	}
	if len(parts) >= 2 && parts[1] == "comments" {
		s.handlePostComments(w, r, postID, uid)
		return
	}
	if len(parts) == 2 && parts[1] == "like" {
		s.handlePostLike(w, r, postID, uid)
		return
	}
	if len(parts) == 2 && parts[1] == "complete" {
		if r.Method != http.MethodPost {
			httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
			return
		}
		s.completePost(w, r, uid, postID)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodGet {
		s.getPost(w, r, uid, postID)
		return
	}
	httpx.WriteJSON(w, 404, map[string]string{"error": "not found"})
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// createPost validates the request, persists an awaiting_upload post and returns
// one signed PUT URL per file. The client must PUT each file with the exact
// Content-Type echoed back (it is part of the V4 signature).
func (s *Service) createPost(w http.ResponseWriter, r *http.Request, uid string) {
	var req createPostRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	productID := strings.TrimSpace(req.ProductID)
	if productID == "" {
		httpx.WriteJSON(w, 400, map[string]string{"error": "product_id is required"})
		return
	}

	caption := strings.TrimSpace(req.Caption)
	if utf8.RuneCountInString(caption) > maxCaptionRunes {
		httpx.WriteJSON(w, 400, map[string]string{
			"error": fmt.Sprintf("caption must be at most %d characters", maxCaptionRunes),
		})
		return
	}

	var typeMap map[string]string
	var maxBytes int64
	switch req.Type {
	case PostTypePhotos:
		if n := len(req.Items); n < minPhotos || n > maxPhotos {
			httpx.WriteJSON(w, 400, map[string]string{"error": fmt.Sprintf("photos require between %d and %d items", minPhotos, maxPhotos)})
			return
		}
		typeMap, maxBytes = allowedPhotoTypes, maxPhotoBytes
	case PostTypeVideo:
		if len(req.Items) != 1 {
			httpx.WriteJSON(w, 400, map[string]string{"error": "video requires exactly 1 item"})
			return
		}
		typeMap, maxBytes = allowedVideoTypes, maxVideoBytes
	default:
		httpx.WriteJSON(w, 400, map[string]string{"error": "type must be 'photos' or 'video'"})
		return
	}

	postID := uuid.NewString()
	now := time.Now().UTC()
	media := make([]PostMedia, 0, len(req.Items))
	uploads := make([]uploadTarget, 0, len(req.Items))

	for i, item := range req.Items {
		ct := strings.ToLower(strings.TrimSpace(item.ContentType))
		ext, ok := typeMap[ct]
		if !ok {
			httpx.WriteJSON(w, 415, map[string]string{"error": "unsupported content_type: " + item.ContentType})
			return
		}
		object := fmt.Sprintf("posts/%s/%s/%d.%s", uid, postID, i, ext)
		url, err := s.media.SignedPutURL(object, ct)
		if err != nil {
			log.Printf("posts: sign put url failed: %v", err)
			httpx.WriteJSON(w, 500, map[string]string{"error": "could not create upload url"})
			return
		}
		media = append(media, PostMedia{Object: object, ContentType: ct})
		uploads = append(uploads, uploadTarget{
			Object:      object,
			ContentType: ct,
			Method:      http.MethodPut,
			UploadURL:   url,
			Headers:     map[string]string{"Content-Type": ct},
			MaxBytes:    maxBytes,
		})
	}

	doc := PostDoc{
		ID:        postID,
		UID:       uid,
		ProductID: productID,
		Type:      req.Type,
		Caption:   caption,
		Media:     media,
		Status:    PostStatusAwaiting,
		CreatedAt: now,
	}
	if _, err := s.fs.Collection(PostsCollection).Doc(postID).Set(r.Context(), doc); err != nil {
		log.Printf("posts: create doc failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not create post"})
		return
	}

	resp := createPostResponse{
		PostID:        postID,
		Status:        PostStatusAwaiting,
		UploadExpires: now.Add(uploadURLTTL).Format(time.RFC3339),
		Uploads:       uploads,
	}
	if req.Type == PostTypeVideo {
		resp.MaxVideoSecond = maxVideoSeconds
	}
	httpx.WriteJSON(w, 201, resp)
}

// completePost verifies every planned object was uploaded, enforces the size cap
// and content-type, then publishes the post. Idempotent: a second call on an
// already-published post returns it unchanged.
func (s *Service) completePost(w http.ResponseWriter, r *http.Request, uid, postID string) {
	ctx := r.Context()
	ref := s.fs.Collection(PostsCollection).Doc(postID)
	snap, err := ref.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
			return
		}
		log.Printf("posts: read failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not read post"})
		return
	}
	var doc PostDoc
	if err := snap.DataTo(&doc); err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not read post"})
		return
	}
	if doc.UID != uid {
		// Don't reveal existence of someone else's post.
		httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
		return
	}
	if doc.Status == PostStatusPublished {
		httpx.WriteJSON(w, 200, doc)
		return
	}

	sizeCap := int64(maxPhotoBytes)
	if doc.Type == PostTypeVideo {
		sizeCap = maxVideoBytes
	}
	for i := range doc.Media {
		attrs, err := s.media.ObjectAttrs(ctx, doc.Media[i].Object)
		if err != nil {
			if err == media.ErrObjectNotExist {
				httpx.WriteJSON(w, 400, map[string]string{"error": "upload incomplete: missing " + doc.Media[i].Object})
				return
			}
			log.Printf("posts: attrs failed: %v", err)
			httpx.WriteJSON(w, 500, map[string]string{"error": "could not verify upload"})
			return
		}
		if attrs.Size > sizeCap {
			// Reject and clean up the oversized object to avoid orphan storage.
			_ = s.media.DeleteObject(ctx, doc.Media[i].Object)
			httpx.WriteJSON(w, 413, map[string]string{"error": fmt.Sprintf("%s exceeds the %d byte limit", doc.Media[i].Object, sizeCap)})
			return
		}
		doc.Media[i].Size = attrs.Size
	}

	now := time.Now().UTC()
	doc.Status = PostStatusPublished
	doc.PublishedAt = &now
	if doc.AuthorLabel == "" {
		doc.AuthorLabel = profile.AuthorDisplayLabel(auth.EmailFromContext(ctx))
	}
	if _, err := ref.Set(ctx, doc); err != nil {
		log.Printf("posts: publish failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not publish post"})
		return
	}
	httpx.WriteJSON(w, 200, doc)
}

// listPosts returns the caller's own posts (newest first) with short-lived
// signed GET URLs for display. Filtering/sorting is done in memory to avoid a
// composite Firestore index at pilot scale.
func (s *Service) listPosts(w http.ResponseWriter, r *http.Request, uid string) {
	ctx := r.Context()
	iter := s.fs.Collection(PostsCollection).Where("uid", "==", uid).Documents(ctx)
	docs, err := iter.GetAll()
	if err != nil {
		log.Printf("posts: list failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not list posts"})
		return
	}

	posts := make([]PostDoc, 0, len(docs))
	for _, d := range docs {
		var p PostDoc
		if err := d.DataTo(&p); err != nil {
			continue
		}
		if p.Status != PostStatusPublished {
			continue
		}
		posts = append(posts, p)
	}
	sort.Slice(posts, func(i, j int) bool { return posts[i].CreatedAt.After(posts[j].CreatedAt) })

	views := make([]postView, 0, len(posts))
	for _, p := range posts {
		urls := make([]string, 0, len(p.Media))
		for _, m := range p.Media {
			if url, err := s.ResolvePostMediaURL(p, m.Object); err == nil {
				urls = append(urls, url)
			}
		}
		views = append(views, postView{PostDoc: p, MediaURLs: urls})
	}
	httpx.WriteJSON(w, 200, map[string]interface{}{"posts": views})
}

func (s *Service) getPost(w http.ResponseWriter, r *http.Request, uid, postID string) {
	ctx := r.Context()
	ref := s.fs.Collection(PostsCollection).Doc(postID)
	snap, err := ref.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
			return
		}
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not read post"})
		return
	}
	var doc PostDoc
	if err := snap.DataTo(&doc); err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not read post"})
		return
	}
	if doc.Status != PostStatusPublished {
		httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
		return
	}
	urls := make([]string, 0, len(doc.Media))
	for _, m := range doc.Media {
		if url, err := s.ResolvePostMediaURL(doc, m.Object); err == nil {
			urls = append(urls, url)
		}
	}
	likedByMe := false
	if uid != "" {
		_, err := ref.Collection(PostLikesSubcollection).Doc(uid).Get(ctx)
		likedByMe = err == nil
	}
	view := postView{PostDoc: doc, MediaURLs: urls}
	httpx.WriteJSON(w, 200, map[string]interface{}{
		"post":        view,
		"liked_by_me": likedByMe,
	})
}
