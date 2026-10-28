package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestMemoryPresignedPutBindsObjectAndRejectsReplay(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	content := []byte("private-image-bytes")
	digest := sha256.Sum256(content)
	sha256Hex := hex.EncodeToString(digest[:])
	authorization, err := store.PresignPut(context.Background(), "images/image-1/source", int64(len(content)), sha256Hex, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !authorization.ExpiresAt.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("upload expiry = %s", authorization.ExpiresAt)
	}
	if authorization.RequiredHeaders["content-length"] != strconv.Itoa(len(content)) ||
		authorization.RequiredHeaders["if-none-match"] != "*" ||
		authorization.RequiredHeaders["x-amz-checksum-sha256"] != base64.StdEncoding.EncodeToString(digest[:]) ||
		authorization.RequiredHeaders["x-amz-tagging"] != unusedImageTag {
		t.Fatalf("upload headers = %#v", authorization.RequiredHeaders)
	}
	if _, err := store.UploadURL(authorization.URL, content, authorization.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
	data, metadata, err := store.ReadObject(context.Background(), "images/image-1/source", 1024)
	if err != nil || !bytes.Equal(data, content) || metadata.SHA256 != sha256Hex {
		t.Fatalf("read uploaded object: metadata=%#v err=%v", metadata, err)
	}
	if got := store.objects["images/image-1/source"].retention; got != "unused" {
		t.Fatalf("new image retention = %q, want unused", got)
	}
	if err := store.RetainImageForJob(context.Background(), "images/image-1/source"); err != nil {
		t.Fatal(err)
	}
	if got := store.objects["images/image-1/source"].retention; got != "job" {
		t.Fatalf("bound image retention = %q, want job", got)
	}
	if err := store.RetainImageForJob(context.Background(), "jobs/job-1/artifact-1"); err == nil {
		t.Fatal("job artifact was accepted by the image retention transition")
	}
	if _, err := store.UploadURL(authorization.URL, content, authorization.RequiredHeaders); err == nil {
		t.Fatal("upload replay replaced or reused the object")
	}
	if _, err := store.PresignPut(context.Background(), "images/image-1/source", int64(len(content)), sha256Hex, time.Minute); err == nil {
		t.Fatal("existing object received another upload URL")
	}
	if _, _, err := store.ReadObject(context.Background(), "images/image-1/source", int64(len(content)-1)); err == nil {
		t.Fatal("bounded read accepted an oversized object")
	}
}

func TestMemoryPresignedPutRejectsTamperingAndWrongContent(t *testing.T) {
	store := NewMemoryStore()
	content := []byte("expected-image")
	digest := sha256.Sum256(content)
	sha256Hex := hex.EncodeToString(digest[:])
	authorization, err := store.PresignPut(context.Background(), "images/image-2/source", int64(len(content)), sha256Hex, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authorization.URL)
	query := parsed.Query()
	query.Set("size", strconv.Itoa(len(content)+1))
	parsed.RawQuery = query.Encode()
	if _, err := store.UploadURL(parsed.String(), content, authorization.RequiredHeaders); err == nil {
		t.Fatal("tampered upload size was accepted")
	}
	if _, err := store.UploadURL(authorization.URL, []byte("tampered-image"), authorization.RequiredHeaders); err == nil {
		t.Fatal("wrong image bytes were accepted")
	}
	headers := make(map[string]string, len(authorization.RequiredHeaders))
	for name, value := range authorization.RequiredHeaders {
		headers[name] = value
	}
	headers["x-amz-checksum-sha256"] = strings.Repeat("A", 44)
	if _, err := store.UploadURL(authorization.URL, content, headers); err == nil {
		t.Fatal("wrong checksum header was accepted")
	}
	now := time.Now()
	store.now = func() time.Time { return now }
	expiring, err := store.PresignPut(context.Background(), "images/image-3/source", int64(len(content)), sha256Hex, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := store.UploadURL(expiring.URL, content, expiring.RequiredHeaders); err == nil {
		t.Fatal("expired upload URL was accepted")
	}
}

type fakeS3API struct {
	head       *s3.HeadObjectOutput
	body       []byte
	headCalls  int
	getCalls   int
	tagCalls   int
	tagging    *s3.PutObjectTaggingInput
	lastBucket string
	lastKey    string
}

func (f *fakeS3API) PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	return nil, errors.New("unexpected PutObject")
}
func (f *fakeS3API) DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	return nil, errors.New("unexpected DeleteObject")
}
func (f *fakeS3API) HeadObject(_ context.Context, input *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.headCalls++
	f.lastBucket, f.lastKey = aws.ToString(input.Bucket), aws.ToString(input.Key)
	return f.head, nil
}
func (f *fakeS3API) GetObject(_ context.Context, input *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.getCalls++
	f.lastBucket, f.lastKey = aws.ToString(input.Bucket), aws.ToString(input.Key)
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(f.body))}, nil
}
func (f *fakeS3API) PutObjectTagging(_ context.Context, input *s3.PutObjectTaggingInput, _ ...func(*s3.Options)) (*s3.PutObjectTaggingOutput, error) {
	f.tagCalls++
	f.tagging = input
	return &s3.PutObjectTaggingOutput{}, nil
}

func TestS3PresignedPutAndBoundedObjectRead(t *testing.T) {
	credentials := aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
	}))
	client := s3.NewFromConfig(aws.Config{Region: "ap-east-1", Credentials: credentials})
	store, err := NewS3Store(client, "private-images")
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("image-content")
	digest := sha256.Sum256(content)
	sha256Hex := hex.EncodeToString(digest[:])
	authorization, err := store.PresignPut(context.Background(), "images/image-4/source", int64(len(content)), sha256Hex, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authorization.URL)
	if err != nil || parsed.Scheme != "https" || !strings.Contains(parsed.Path, "images/image-4/source") {
		t.Fatalf("S3 upload URL = %q, %v", authorization.URL, err)
	}
	if authorization.RequiredHeaders["if-none-match"] != "*" ||
		authorization.RequiredHeaders["x-amz-checksum-sha256"] != base64.StdEncoding.EncodeToString(digest[:]) ||
		authorization.RequiredHeaders["x-amz-server-side-encryption"] != "AES256" ||
		authorization.RequiredHeaders["x-amz-tagging"] != unusedImageTag {
		t.Fatalf("S3 upload headers = %#v", authorization.RequiredHeaders)
	}
	fake := &fakeS3API{head: &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(content)))}, body: content}
	store.client = fake
	data, metadata, err := store.ReadObject(context.Background(), "images/image-4/source", 1024)
	if err != nil || !bytes.Equal(data, content) || metadata.SHA256 != sha256Hex {
		t.Fatalf("S3 read: metadata=%#v err=%v", metadata, err)
	}
	if fake.headCalls != 1 || fake.getCalls != 1 || fake.lastBucket != "private-images" || fake.lastKey != "images/image-4/source" {
		t.Fatalf("S3 read calls = %#v", fake)
	}
	fake.head.ContentLength = aws.Int64(2048)
	if _, _, err := store.ReadObject(context.Background(), "images/image-4/source", 1024); err == nil {
		t.Fatal("S3 read accepted oversized head metadata")
	}
	if fake.getCalls != 1 {
		t.Fatal("oversized object body was downloaded")
	}
	if err := store.RetainImageForJob(context.Background(), "images/image-4/source"); err != nil {
		t.Fatal(err)
	}
	if fake.tagCalls != 1 || fake.tagging == nil || len(fake.tagging.Tagging.TagSet) != 1 ||
		aws.ToString(fake.tagging.Tagging.TagSet[0].Key) != imageRetentionTag ||
		aws.ToString(fake.tagging.Tagging.TagSet[0].Value) != "job" ||
		aws.ToString(fake.tagging.Key) != "images/image-4/source" {
		t.Fatalf("S3 job retention tagging = %#v", fake.tagging)
	}
}
