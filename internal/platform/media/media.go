// Package media keeps goal photos in the private S3 bucket family-hub-media
// (Di approved S3 on 2026-11-23: one bucket for stg and prod, every photo
// flat under dreams/). The app never gets AWS credentials: it uploads with a
// short presigned POST limited to one key, one content type and 5 MB, and
// reads with a short presigned GET. Photos are only signed for goals in the
// caller's own family partition (S7).
package media

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	// Prefix of every goal photo.
	DreamsPrefix = "dreams/"
	// Prefix of every vocabulary picture (BE-18).
	VocabPrefix = "vocab/"
	// Prefix of every word's pronunciation, an MP3 (Di, 27/11).
	SoundPrefix = "soundtext/"
	// ContentType is the type of a picture (the app sends JPEG).
	ContentType = "image/jpeg"
	// SoundType is the type of a pronunciation file.
	SoundType = "audio/mpeg"
	// MaxBytes caps one upload.
	MaxBytes = 5 * 1024 * 1024
	// UploadTTL and ReadTTL keep presigned URLs short-lived.
	UploadTTL = 5 * time.Minute
	ReadTTL   = 15 * time.Minute
)

// Upload is what the app needs for a multipart POST straight to S3.
type Upload struct {
	URL       string            `json:"url"`
	Fields    map[string]string `json:"fields"`
	ExpiresAt string            `json:"expiresAt"`
}

// Store signs uploads and reads, checks that an object exists and deletes
// one that nothing refers to any more.
type Store interface {
	PresignUpload(ctx context.Context, key string) (Upload, error)
	PresignGet(ctx context.Context, key string) (string, error)
	Exists(ctx context.Context, key string) (bool, error)
	Delete(ctx context.Context, key string) error
}

// S3 is the real Store.
type S3 struct {
	Client  *s3.Client
	Presign *s3.PresignClient
	Bucket  string
	Now     func() time.Time
}

// NewS3 builds the store for a bucket.
func NewS3(client *s3.Client, bucket string) *S3 {
	return &S3{Client: client, Presign: s3.NewPresignClient(client), Bucket: bucket, Now: time.Now}
}

// TypeOf is the only content type accepted for key: MP3 for a ".mp3" key,
// JPEG otherwise.
func TypeOf(key string) string {
	if strings.HasSuffix(key, ".mp3") {
		return SoundType
	}
	return ContentType
}

// PresignUpload signs a POST for exactly key, of TypeOf(key) only, at most
// 5 MB.
func (m *S3) PresignUpload(ctx context.Context, key string) (Upload, error) {
	contentType := TypeOf(key)
	req, err := m.Presign.PresignPostObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(m.Bucket), Key: aws.String(key),
	}, func(o *s3.PresignPostOptions) {
		o.Expires = UploadTTL
		o.Conditions = []any{
			[]any{"content-length-range", 1, MaxBytes},
			map[string]string{"Content-Type": contentType},
		}
	})
	if err != nil {
		return Upload{}, err
	}
	fields := map[string]string{"Content-Type": contentType}
	for k, v := range req.Values {
		fields[k] = v
	}
	return Upload{URL: req.URL, Fields: fields, ExpiresAt: m.Now().Add(UploadTTL).UTC().Format(time.RFC3339)}, nil
}

// PresignGet signs a short read of key.
func (m *S3) PresignGet(ctx context.Context, key string) (string, error) {
	req, err := m.Presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(m.Bucket), Key: aws.String(key),
	}, s3.WithPresignExpires(ReadTTL))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

// Exists reports whether key was uploaded.
func (m *S3) Exists(ctx context.Context, key string) (bool, error) {
	_, err := m.Client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(m.Bucket), Key: aws.String(key)})
	var nf *types.NotFound
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &nf):
		return false, nil
	default:
		return false, err
	}
}

// Delete removes key; a missing key is not an error.
func (m *S3) Delete(ctx context.Context, key string) error {
	_, err := m.Client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(m.Bucket), Key: aws.String(key)})
	return err
}

// Memory is a Store for tests: keys become "uploaded" with MarkUploaded.
type Memory struct{ uploaded map[string]bool }

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory { return &Memory{uploaded: map[string]bool{}} }

// MarkUploaded pretends the app finished uploading key.
func (m *Memory) MarkUploaded(key string) { m.uploaded[key] = true }

func (m *Memory) PresignUpload(_ context.Context, key string) (Upload, error) {
	return Upload{URL: "https://media.example/upload", Fields: map[string]string{"key": key, "Content-Type": TypeOf(key)}}, nil
}

func (m *Memory) PresignGet(_ context.Context, key string) (string, error) {
	return "https://media.example/" + key + "?signed", nil
}

func (m *Memory) Exists(_ context.Context, key string) (bool, error) { return m.uploaded[key], nil }

func (m *Memory) Delete(_ context.Context, key string) error {
	delete(m.uploaded, key)
	return nil
}
