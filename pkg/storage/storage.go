package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/najm-x/nova/config"
)

// ErrObjectNotFound is returned by Storage.Get when the key does not exist.
var ErrObjectNotFound = errors.New("storage: object not found")

// Storage is a minimal object-store abstraction (easy to mock in tests).
type Storage interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
}

type r2Storage struct {
	client *s3.Client
	bucket string
}

// NewR2Storage creates a Cloudflare R2 client (S3 compatible).
func NewR2Storage(ctx context.Context, cfg config.CloudflareConfig) (Storage, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("auto"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKeyId, cfg.AccessKeySecret, ""),
		),
	)
	if err != nil {
		return nil, err
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = &[]string{fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.AccountId)}[0]
	})

	return &r2Storage{client: client, bucket: cfg.BucketName}, nil
}

func (s *r2Storage) Put(ctx context.Context, key string, data []byte, contentType string) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         &key,
		Body:        bytes.NewReader(data),
		ContentType: &contentType,
	})
	return err
}

// maxStoredObjectSize caps how much we read back from the bucket
// (MaxFileSize + encryption overhead + some slack).
const maxStoredObjectSize = MaxFileSize + (1 << 10)

func (s *r2Storage) Get(ctx context.Context, key string) ([]byte, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &s.bucket,
		Key:    &key,
	})
	if err != nil {
		var nsk *types.NoSuchKey
		if errors.As(err, &nsk) {
			return nil, ErrObjectNotFound
		}
		return nil, err
	}
	defer out.Body.Close()

	data, err := io.ReadAll(io.LimitReader(out.Body, maxStoredObjectSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxStoredObjectSize {
		return nil, fmt.Errorf("storage: object %q exceeds max size", key)
	}
	return data, nil
}

func (s *r2Storage) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: &s.bucket,
		Key:    &key,
	})
	return err
}
