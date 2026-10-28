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

type S3API interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObjectTagging(context.Context, *s3.PutObjectTaggingInput, ...func(*s3.Options)) (*s3.PutObjectTaggingOutput, error)
}

// S3Store has no public-object or bucket-list operation. Server-side encryption
// is set on every write; the bucket policy separately blocks public access/TLS.
type S3Store struct {
	client  S3API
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

func (s *S3Store) RetainImageForJob(ctx context.Context, key string) error {
	if !validImageRetentionKey(key) {
		return errors.New("invalid private image key")
	}
	_, err := s.client.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
		Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String(imageRetentionTag), Value: aws.String("job")}}},
	})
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

func (s *S3Store) ReadObject(ctx context.Context, key string, maxBytes int64) ([]byte, ObjectMetadata, error) {
	if key == "" || maxBytes <= 0 {
		return nil, ObjectMetadata{}, errors.New("object key and positive read limit are required")
	}
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, ObjectMetadata{}, err
	}
	if head.ContentLength == nil || *head.ContentLength < 0 || *head.ContentLength > maxBytes {
		return nil, ObjectMetadata{}, errors.New("object size exceeds the read limit")
	}
	response, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, ObjectMetadata{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, ObjectMetadata{}, err
	}
	if int64(len(data)) > maxBytes || int64(len(data)) != *head.ContentLength {
		return nil, ObjectMetadata{}, errors.New("object size changed during read")
	}
	digest := sha256.Sum256(data)
	return data, ObjectMetadata{Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}, nil
}

var _ Store = (*S3Store)(nil)
