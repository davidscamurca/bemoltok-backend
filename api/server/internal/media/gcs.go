package media

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"time"

	"cloud.google.com/go/storage"
	iamcredentials "google.golang.org/api/iamcredentials/v1"
)

const (
	// UploadURLTTL is the lifetime of V4 signed PUT URLs issued to clients.
	UploadURLTTL = 15 * time.Minute
	// ViewURLTTL is the lifetime of V4 signed GET URLs issued for media reads.
	ViewURLTTL = 60 * time.Minute
)

// ErrObjectNotExist is returned by ObjectAttrs when the GCS object does not exist.
var ErrObjectNotExist = storage.ErrObjectNotExist

// Store wraps a GCS bucket and an IAM signBlob V4 URL signer.
type Store struct {
	bucket   *storage.BucketHandle
	signerSA string // SA email used as GoogleAccessID for V4 signing
	iam      *iamcredentials.Service
}

// NewStore wires the GCS bucket and the IAM-based URL signer. The signer uses
// iamcredentials.SignBlob (no private key on disk), so the runtime SA needs
// roles/iam.serviceAccountTokenCreator on itself.
func NewStore(ctx context.Context, bucketName, signerSA string) (*Store, error) {
	sc, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage.NewClient: %w", err)
	}
	iamSvc, err := iamcredentials.NewService(ctx)
	if err != nil {
		return nil, fmt.Errorf("iamcredentials.NewService: %w", err)
	}
	return &Store{
		bucket:   sc.Bucket(bucketName),
		signerSA: signerSA,
		iam:      iamSvc,
	}, nil
}

// signBytes signs with the runtime service account via the IAM Credentials API.
func (s *Store) signBytes(b []byte) ([]byte, error) {
	resp, err := s.iam.Projects.ServiceAccounts.SignBlob(
		"projects/-/serviceAccounts/"+s.signerSA,
		&iamcredentials.SignBlobRequest{Payload: base64.StdEncoding.EncodeToString(b)},
	).Do()
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(resp.SignedBlob)
}

// SignedPutURL returns a V4 signed PUT URL bound to contentType.
func (s *Store) SignedPutURL(object, contentType string) (string, error) {
	return s.bucket.SignedURL(object, &storage.SignedURLOptions{
		Scheme:         storage.SigningSchemeV4,
		Method:         http.MethodPut,
		Expires:        time.Now().Add(UploadURLTTL),
		ContentType:    contentType,
		GoogleAccessID: s.signerSA,
		SignBytes:      s.signBytes,
	})
}

// SignedGetURL returns a short-lived V4 signed GET URL for reading object.
func (s *Store) SignedGetURL(object string) (string, error) {
	return s.bucket.SignedURL(object, &storage.SignedURLOptions{
		Scheme:         storage.SigningSchemeV4,
		Method:         http.MethodGet,
		Expires:        time.Now().Add(ViewURLTTL),
		GoogleAccessID: s.signerSA,
		SignBytes:      s.signBytes,
	})
}

// ObjectAttrs returns metadata attributes for the given GCS object.
func (s *Store) ObjectAttrs(ctx context.Context, object string) (*storage.ObjectAttrs, error) {
	return s.bucket.Object(object).Attrs(ctx)
}

// DeleteObject deletes the given GCS object.
func (s *Store) DeleteObject(ctx context.Context, object string) error {
	return s.bucket.Object(object).Delete(ctx)
}
