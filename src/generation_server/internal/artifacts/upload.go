package artifacts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func uploadParameters(key string, size int64, sha256Hex string, ttl time.Duration) (string, error) {
	if key == "" || size <= 0 || ttl <= 0 || ttl > 15*time.Minute {
		return "", errors.New("upload key, positive size and TTL in (0, 15m] are required")
	}
	if len(sha256Hex) != 64 || strings.ToLower(sha256Hex) != sha256Hex {
		return "", errors.New("upload SHA-256 must be lowercase hexadecimal")
	}
	digest, err := hex.DecodeString(sha256Hex)
	if err != nil || len(digest) != 32 {
		return "", errors.New("upload SHA-256 is invalid")
	}
	return base64.StdEncoding.EncodeToString(digest), nil
}

func (s *MemoryStore) uploadSignature(key string, size int64, sha256Hex string, expires int64) string {
	mac := hmac.New(sha256.New, s.key[:])
	fmt.Fprintf(mac, "PUT\x00%s\x00%d\x00%s\x00%d", key, size, sha256Hex, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *MemoryStore) PresignPut(_ context.Context, key string, size int64, sha256Hex string, ttl time.Duration) (UploadAuthorization, error) {
	checksum, err := uploadParameters(key, size, sha256Hex, ttl)
	if err != nil {
		return UploadAuthorization{}, err
	}
	s.mu.Lock()
	_, exists := s.objects[key]
	s.mu.Unlock()
	if exists {
		return UploadAuthorization{}, errors.New("object already exists")
	}
	expires := s.now().Add(ttl)
	encodedKey := base64.RawURLEncoding.EncodeToString([]byte(key))
	rawURL := fmt.Sprintf("memory://upload?key=%s&size=%d&sha256=%s&expires=%d&signature=%s",
		url.QueryEscape(encodedKey), size, sha256Hex, expires.Unix(), url.QueryEscape(s.uploadSignature(key, size, sha256Hex, expires.Unix())))
	return UploadAuthorization{
		URL: rawURL,
		RequiredHeaders: map[string]string{
			"content-length":        strconv.FormatInt(size, 10),
			"if-none-match":         "*",
			"x-amz-checksum-sha256": checksum,
			"x-amz-tagging":         unusedImageTag,
		},
		ExpiresAt: expires.UTC(),
	}, nil
}

func (s *MemoryStore) UploadURL(rawURL string, body []byte, headers map[string]string) (ObjectMetadata, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "memory" || parsed.Host != "upload" {
		return ObjectMetadata{}, errors.New("invalid memory upload URL")
	}
	query := parsed.Query()
	keyBytes, err := base64.RawURLEncoding.DecodeString(query.Get("key"))
	if err != nil {
		return ObjectMetadata{}, err
	}
	key := string(keyBytes)
	size, sizeErr := strconv.ParseInt(query.Get("size"), 10, 64)
	expires, expiryErr := strconv.ParseInt(query.Get("expires"), 10, 64)
	sha256Hex := query.Get("sha256")
	if sizeErr != nil || expiryErr != nil || s.now().Unix() >= expires {
		return ObjectMetadata{}, errors.New("expired or invalid upload URL")
	}
	expected := s.uploadSignature(key, size, sha256Hex, expires)
	if !hmac.Equal([]byte(expected), []byte(query.Get("signature"))) {
		return ObjectMetadata{}, errors.New("invalid upload URL signature")
	}
	checksum, err := uploadParameters(key, size, sha256Hex, time.Minute)
	if err != nil || headers["content-length"] != strconv.FormatInt(size, 10) ||
		headers["if-none-match"] != "*" || headers["x-amz-checksum-sha256"] != checksum ||
		headers["x-amz-tagging"] != unusedImageTag {
		return ObjectMetadata{}, errors.New("required upload headers do not match")
	}
	if int64(len(body)) != size {
		return ObjectMetadata{}, errors.New("uploaded size does not match")
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != sha256Hex {
		return ObjectMetadata{}, errors.New("uploaded SHA-256 does not match")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.objects[key]; exists {
		return ObjectMetadata{}, errors.New("upload replay cannot replace an object")
	}
	s.objects[key] = memoryObject{data: append([]byte(nil), body...), retention: "unused"}
	return ObjectMetadata{Size: size, SHA256: sha256Hex}, nil
}

func (s *MemoryStore) ReadObject(_ context.Context, key string, maxBytes int64) ([]byte, ObjectMetadata, error) {
	if key == "" || maxBytes <= 0 {
		return nil, ObjectMetadata{}, errors.New("object key and positive read limit are required")
	}
	s.mu.Lock()
	object, exists := s.objects[key]
	s.mu.Unlock()
	if !exists {
		return nil, ObjectMetadata{}, errors.New("object not found")
	}
	if int64(len(object.data)) > maxBytes {
		return nil, ObjectMetadata{}, errors.New("object size exceeds the read limit")
	}
	data := append([]byte(nil), object.data...)
	digest := sha256.Sum256(data)
	return data, ObjectMetadata{Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}, nil
}

func (s *S3Store) PresignPut(ctx context.Context, key string, size int64, sha256Hex string, ttl time.Duration) (UploadAuthorization, error) {
	checksum, err := uploadParameters(key, size, sha256Hex, ttl)
	if err != nil {
		return UploadAuthorization{}, err
	}
	request, err := s.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), ContentLength: aws.Int64(size),
		ChecksumSHA256: aws.String(checksum), IfNoneMatch: aws.String("*"),
		CacheControl:         aws.String("private, no-store"),
		ServerSideEncryption: s3types.ServerSideEncryptionAes256,
		Tagging:              aws.String(unusedImageTag),
		Metadata:             map[string]string{"schema": "fengshen-v3-image-1"},
	}, func(options *s3.PresignOptions) { options.Expires = ttl })
	if err != nil {
		return UploadAuthorization{}, err
	}
	headers := make(map[string]string, len(request.SignedHeader)+3)
	for name, values := range request.SignedHeader {
		if strings.EqualFold(name, "host") || len(values) == 0 {
			continue
		}
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	headers["content-length"] = strconv.FormatInt(size, 10)
	headers["if-none-match"] = "*"
	headers["x-amz-checksum-sha256"] = checksum
	expiresAt := time.Now().Add(ttl).UTC()
	if parsed, parseErr := url.Parse(request.URL); parseErr == nil {
		started, startErr := time.Parse("20060102T150405Z", parsed.Query().Get("X-Amz-Date"))
		seconds, secondsErr := strconv.ParseInt(parsed.Query().Get("X-Amz-Expires"), 10, 64)
		if startErr == nil && secondsErr == nil && seconds > 0 {
			expiresAt = started.Add(time.Duration(seconds) * time.Second)
		}
	}
	return UploadAuthorization{URL: request.URL, RequiredHeaders: headers, ExpiresAt: expiresAt}, nil
}
