package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

type S3Config struct {
	Bucket         string
	Region         string
	Endpoint       string
	Prefix         string
	ForcePathStyle bool
}

// S3 works with any S3-compatible service; Cloudflare R2 and MinIO differ only
// in endpoint, region and credentials.
type S3 struct {
	client *s3.Client
	bucket string
	prefix string
}

func NewS3(ctx context.Context, cfg S3Config) (*S3, error) {
	loaded, err := config.LoadDefaultConfig(ctx, config.WithRegion(cfg.Region))
	if err != nil {
		return nil, fmt.Errorf("load S3 configuration: %w", err)
	}
	client := s3.NewFromConfig(loaded, func(options *s3.Options) {
		options.UsePathStyle = cfg.ForcePathStyle
		if cfg.Endpoint != "" {
			options.BaseEndpoint = aws.String(cfg.Endpoint)
			// Compatible services do not all know the newer default checksums.
			options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			options.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
	return &S3{client: client, bucket: cfg.Bucket, prefix: strings.Trim(cfg.Prefix, "/")}, nil
}

func (s *S3) key(key string) *string {
	if s.prefix != "" {
		key = s.prefix + "/" + key
	}
	return &key
}

func (s *S3) Put(ctx context.Context, key string, data []byte, contentType string) (Metadata, error) {
	if err := checkKey(key); err != nil {
		return Metadata{}, err
	}
	if _, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: s.key(key), Body: bytes.NewReader(data), ContentType: &contentType,
	}); err != nil {
		return Metadata{}, err
	}
	metadata, err := s.Head(ctx, key)
	if err != nil {
		return Metadata{}, err
	}
	if metadata == nil {
		return Metadata{}, domain.BlobNotFound(key)
	}
	return *metadata, nil
}

func (s *S3) Get(ctx context.Context, key string) (Object, error) {
	if err := checkKey(key); err != nil {
		return Object{}, err
	}
	response, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: s.key(key)})
	if isNotFound(err) {
		return Object{}, domain.BlobNotFound(key)
	}
	if err != nil {
		return Object{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return Object{}, err
	}
	return Object{
		Metadata: metadataOf(key, int64(len(data)), response.ContentType, response.ETag, response.LastModified),
		Data:     data,
	}, nil
}

func (s *S3) Head(ctx context.Context, key string) (*Metadata, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	response, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: s.key(key)})
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	metadata := metadataOf(key, aws.ToInt64(response.ContentLength), response.ContentType, response.ETag, response.LastModified)
	return &metadata, nil
}

func metadataOf(key string, size int64, contentType, etag *string, modified *time.Time) Metadata {
	metadata := Metadata{Key: key, Size: size, ContentType: contentType}
	if etag != nil {
		plain := strings.Trim(*etag, `"`)
		metadata.ETag = &plain
	}
	if modified != nil {
		metadata.LastModified = modified.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return metadata
}

func isNotFound(err error) bool {
	var response *awshttp.ResponseError
	return errors.As(err, &response) && response.HTTPStatusCode() == http.StatusNotFound
}
