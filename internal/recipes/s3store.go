package recipes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Store keeps files in an S3-compatible bucket (a Ceph RGW bucket
// provisioned by a Rook ObjectBucketClaim in production).
type S3Store struct {
	client *minio.Client
	bucket string
}

type S3Config struct {
	Endpoint  string // host[:port], no scheme
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	UseTLS    bool
}

func NewS3Store(ctx context.Context, cfg S3Config) (*S3Store, error) {
	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseTLS,
		Region: cfg.Region,
		// RGW buckets from Rook are addressed by path, not subdomain.
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, err
	}
	ok, err := client.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("checking bucket %q: %w", cfg.Bucket, err)
	}
	if !ok {
		return nil, fmt.Errorf("bucket %q does not exist", cfg.Bucket)
	}
	return &S3Store{client: client, bucket: cfg.Bucket}, nil
}

func (s *S3Store) Put(ctx context.Context, id, contentType string, data []byte) error {
	key, err := objectKey(id)
	if err != nil {
		return err
	}
	_, err = s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: contentType})
	return err
}

func (s *S3Store) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	key, err := objectKey(id)
	if err != nil {
		return nil, err
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	// GetObject is lazy; Stat surfaces a missing object now.
	if _, err := obj.Stat(); err != nil {
		obj.Close()
		return nil, err
	}
	return obj, nil
}

func (s *S3Store) Remove(ctx context.Context, id string) error {
	key, err := objectKey(id)
	if err != nil {
		return err
	}
	err = s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
	var resp minio.ErrorResponse
	if errors.As(err, &resp) && resp.Code == "NoSuchKey" {
		return nil
	}
	return err
}

// StorageConfig selects where file bytes live: an S3 bucket when S3Host is
// set (production: a Rook ObjectBucketClaim's bucket), otherwise Dir.
type StorageConfig struct {
	Dir         string
	S3Host      string
	S3Port      string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3Region    string
	S3TLS       bool
}

// OpenFileStore returns the configured FileStore and a short description
// of it for logs (never including credentials).
func OpenFileStore(ctx context.Context, cfg StorageConfig) (FileStore, string, error) {
	if cfg.S3Host == "" {
		if err := os.MkdirAll(cfg.Dir, 0o750); err != nil {
			return nil, "", fmt.Errorf("files directory %s is not writable: %w", cfg.Dir, err)
		}
		return &DirStore{Dir: cfg.Dir}, "dir " + cfg.Dir, nil
	}
	endpoint := cfg.S3Host
	if cfg.S3Port != "" {
		endpoint = net.JoinHostPort(cfg.S3Host, cfg.S3Port)
	}
	store, err := NewS3Store(ctx, S3Config{
		Endpoint: endpoint, Bucket: cfg.S3Bucket, AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey, Region: cfg.S3Region, UseTLS: cfg.S3TLS,
	})
	if err != nil {
		return nil, "", err
	}
	return store, fmt.Sprintf("s3 %s/%s", endpoint, cfg.S3Bucket), nil
}
