package social

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/google/uuid"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/httpx"
)

const (
	PostLikesSubcollection = "likes"
	PostCommentsCollection = "post_comments"
)

type postCommentDoc struct {
	ID           string     `json:"id" firestore:"id"`
	UID          string     `json:"uid" firestore:"uid"`
	Email        string     `json:"-" firestore:"email,omitempty"`
	DisplayLabel string     `json:"author_label" firestore:"display_label"`
	PostID       string     `json:"post_id" firestore:"post_id"`
	ParentID     string     `json:"parent_id,omitempty" firestore:"parent_id,omitempty"`
	Text         string     `json:"text" firestore:"text"`
	CreatedAt    time.Time  `json:"created_at" firestore:"created_at"`
	LikeCount    int        `json:"like_count" firestore:"like_count"`
	LikedByMe    bool       `json:"liked_by_me"`
	Status       string     `json:"status" firestore:"status"`
	ReportedCount int       `json:"reported_count,omitempty" firestore:"reported_count,omitempty"`
	ModerationReason string `json:"moderation_reason,omitempty" firestore:"moderation_reason,omitempty"`
	ModeratedAt  *time.Time `json:"moderated_at,omitempty" firestore:"moderated_at,omitempty"`
	ModeratedBy  string     `json:"moderated_by,omitempty" firestore:"moderated_by,omitempty"`
}

func (s *Service) postPublished(ctx context.Context, postID string) (*PostDoc, error) {
	ref := s.fs.Collection(PostsCollection).Doc(postID)
	snap, err := ref.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, errPostNotFound
		}
		return nil, err
	}
	var doc PostDoc
	if err := snap.DataTo(&doc); err != nil {
		return nil, err
	}
	if doc.Status != PostStatusPublished {
		return nil, errPostNotFound
	}
	if doc.ID == "" {
		doc.ID = snap.Ref.ID
	}
	return &doc, nil
}

var errPostNotFound = errors.New("post not found")

func (s *Service) handlePostLike(w http.ResponseWriter, r *http.Request, postID, uid string) {
	ctx := r.Context()
	if _, err := s.postPublished(ctx, postID); err != nil {
		code, msg := 404, "post not found"
		httpx.WriteJSON(w, code, map[string]string{"error": msg})
		return
	}
	postRef := s.fs.Collection(PostsCollection).Doc(postID)
	likeRef := postRef.Collection(PostLikesSubcollection).Doc(uid)
	switch r.Method {
	case http.MethodPut:
		err := s.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			snap, err := tx.Get(postRef)
			if err != nil {
				return err
			}
			var doc PostDoc
			if err := snap.DataTo(&doc); err != nil {
				return err
			}
			if _, err := tx.Get(likeRef); err == nil {
				return nil
			} else if status.Code(err) != codes.NotFound {
				return err
			}
			if err := tx.Set(likeRef, map[string]interface{}{"uid": uid, "created_at": time.Now().UTC()}); err != nil {
				return err
			}
			return tx.Update(postRef, []firestore.Update{{Path: "like_count", Value: firestore.Increment(1)}})
		})
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]string{"status": "ok"})
	case http.MethodDelete:
		err := s.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			snap, err := tx.Get(postRef)
			if err != nil {
				return err
			}
			var doc PostDoc
			if err := snap.DataTo(&doc); err != nil {
				return err
			}
			if _, err := tx.Get(likeRef); err != nil {
				if status.Code(err) == codes.NotFound {
					return nil
				}
				return err
			}
			if err := tx.Delete(likeRef); err != nil {
				return err
			}
			next := doc.LikeCount - 1
			if next < 0 {
				next = 0
			}
			return tx.Update(postRef, []firestore.Update{{Path: "like_count", Value: next}})
		})
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]string{"status": "ok"})
	default:
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func (s *Service) handlePostComments(w http.ResponseWriter, r *http.Request, postID, uid string) {
	ctx := r.Context()
	if _, err := s.postPublished(ctx, postID); err != nil {
		httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.listPostComments(ctx, postID, uid)
		if err != nil {
			httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]interface{}{"comments": items})
	case http.MethodPost:
		req, ok := decodeCreateCommentRequest(w, r)
		if !ok {
			return
		}
		text := strings.TrimSpace(req.Text)
		if text == "" || len(text) > 2000 {
			httpx.WriteJSON(w, 400, map[string]string{"error": "invalid text"})
			return
		}
		c, err := s.createPostComment(ctx, uid, auth.EmailFromContext(r.Context()), postID, strings.TrimSpace(req.ParentID), text)
		if err != nil {
			code, msg := mapCommentStoreError(err)
			if strings.Contains(msg, "parent") {
				code = 400
			}
			httpx.WriteJSON(w, code, map[string]string{"error": msg})
			return
		}
		httpx.WriteJSON(w, 201, c)
	default:
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func (s *Service) listPostComments(ctx context.Context, postID, viewerUID string) ([]postCommentDoc, error) {
	iter := s.fs.Collection(PostCommentsCollection).
		Where("post_id", "==", postID).
		Limit(200).
		Documents(ctx)
	defer iter.Stop()
	out := make([]postCommentDoc, 0)
	for {
		d, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var c postCommentDoc
		if err := d.DataTo(&c); err != nil {
			continue
		}
		if c.ID == "" {
			c.ID = d.Ref.ID
		}
		if !commentVisibleStatus(c.Status) {
			continue
		}
		if viewerUID != "" {
			_, err := d.Ref.Collection(commentLikesSubcollection).Doc(viewerUID).Get(ctx)
			c.LikedByMe = err == nil
		}
		out = append(out, c)
	}
	sortCommentsByCreatedAtPost(out)
	return out, nil
}

func sortCommentsByCreatedAtPost(out []postCommentDoc) {
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.Before(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
}

func (s *Service) createPostComment(ctx context.Context, uid, email, postID, parentID, text string) (*postCommentDoc, error) {
	parentID = strings.TrimSpace(parentID)
	if parentID != "" {
		snap, err := s.fs.Collection(PostCommentsCollection).Doc(parentID).Get(ctx)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, errParentNotFound
			}
			return nil, err
		}
		var parent postCommentDoc
		if err := snap.DataTo(&parent); err != nil {
			return nil, err
		}
		if parent.PostID != postID {
			return nil, errParentWrongProduct
		}
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	c := postCommentDoc{
		ID: id, UID: uid, Email: email, DisplayLabel: profile.AuthorDisplayLabel(email),
		PostID: postID, ParentID: parentID, Text: text, CreatedAt: now,
		LikeCount: 0, Status: commentStatusPublished,
	}
	_, err := s.fs.Collection(PostCommentsCollection).Doc(id).Set(ctx, c)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Service) handlePostCommentLike(w http.ResponseWriter, r *http.Request, postID, commentID, uid string) {
	ctx := r.Context()
	if _, err := s.postPublished(ctx, postID); err != nil {
		httpx.WriteJSON(w, 404, map[string]string{"error": "post not found"})
		return
	}
	commentRef := s.fs.Collection(PostCommentsCollection).Doc(commentID)
	likeRef := commentRef.Collection(commentLikesSubcollection).Doc(uid)
	err := s.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(commentRef)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return errCommentNotFound
			}
			return err
		}
		var doc postCommentDoc
		if err := snap.DataTo(&doc); err != nil {
			return err
		}
		if doc.PostID != postID {
			return errCommentNotFound
		}
		_, likeErr := tx.Get(likeRef)
		likeExists := likeErr == nil
		if likeErr != nil && status.Code(likeErr) != codes.NotFound {
			return likeErr
		}
		if r.Method == http.MethodPut {
			if likeExists {
				return nil
			}
			if err := tx.Set(likeRef, map[string]interface{}{"uid": uid, "created_at": time.Now().UTC()}); err != nil {
				return err
			}
			return tx.Update(commentRef, []firestore.Update{{Path: "like_count", Value: firestore.Increment(1)}})
		}
		if !likeExists {
			return nil
		}
		if err := tx.Delete(likeRef); err != nil {
			return err
		}
		next := doc.LikeCount - 1
		if next < 0 {
			next = 0
		}
		return tx.Update(commentRef, []firestore.Update{{Path: "like_count", Value: next}})
	})
	if err != nil {
		code, msg := mapCommentStoreError(err)
		httpx.WriteJSON(w, code, map[string]string{"error": msg})
		return
	}
	httpx.WriteJSON(w, 200, map[string]string{"status": "ok"})
}
