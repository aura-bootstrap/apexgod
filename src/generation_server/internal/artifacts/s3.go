package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type countingReader struct {
	reader io.Reader
	count  int64
}

func (r *countingReader) Read(buffer []byte) (int, error) {
	count, err := r.reader.Read(buffer)
	r.count += int64(count)
	return count, err
}

// S3Store has no public-object or bucket-list operation. Server-side encryption
// is set on every write; the bucket policy separately blocks public access/TLS.
type S3Store struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
}

func NewS3Store(client *s3.Client, bucket string) (*S3Store, error) {
	if client == nil || bucket == "" {
		return nil, errors.New("S3 client and private bucket are required")
	}
	return &S3Store{client: client, presign: s3.NewPresignClient(client), bucket: bucket}, nil
}

func (s *S3Store) Put(ctx context.Context, key string, reader io.Reader) (ObjectMetadata, error) {
	if key == "" || reader == nil {
		return ObjectMetadata{}, errors.New("object key and body are required")
	}
	hash := sha256.New()
	counted := &countingReader{reader: io.TeeReader(reader, hash)}
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), Body: counted,
		ContentType:          aws.String("application/octet-stream"),
		ServerSideEncryption: s3types.ServerSideEncryptionAes256,
		CacheControl:         aws.String("private, no-store"),
		Metadata:             map[string]string{"schema": "fengshen-v3-artifact-1"},
	})
	if err != nil {
		return ObjectMetadata{}, err
	}
	return ObjectMetadata{Size: counted.count, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	return err
}

func (s *S3Store) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > 15*time.Minute {
		return "", errors.New("download TTL must be in (0, 15m]")
	}
	request, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
		ResponseCacheControl:       aws.String("private, no-store"),
		ResponseContentDisposition: aws.String("attachment"),
	}, func(options *s3.PresignOptions) { options.Expires = ttl })
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

var _ Store = (*S3Store)(nil)
