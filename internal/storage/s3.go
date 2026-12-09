package storage

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
)

type S3 struct {
	client     *s3.Client
	uploader   *transfermanager.Client
	presigner  *s3.PresignClient
	bucket     string
	prefix     string
	presignTTL time.Duration
	httpClient http.Client
}

func NewS3(ctx context.Context, cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("S3_BUCKET is required when STORAGE_DRIVER=s3")
	}
	if (cfg.AccessKey == "") != (cfg.SecretKey == "") {
		return nil, errors.New("S3_ACCESS_KEY and S3_SECRET_KEY must be set together")
	}

	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	opts, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region), awsconfig.WithHTTPClient(
		awshttp.NewBuildableClient().WithTransportOptions(func(tr *http.Transport) {
			tr.TLSClientConfig = &tls.Config{
				MinVersion: tls.VersionTLS12,
				MaxVersion: tls.VersionTLS12,
			}
		}),
	))
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}
	if cfg.AccessKey != "" {
		opts.Credentials = credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")
	}

	endpoint := normalizeEndpoint(cfg.Endpoint)
	publicEndpoint := normalizeEndpoint(cfg.PublicEndpoint)
	client := s3.NewFromConfig(opts, func(o *s3.Options) {
		o.UsePathStyle = cfg.UsePathStyle
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})

	// Presigned URLs are signed for the public endpoint when set, so clients can
	// download via a host the server itself may not be able to reach.
	signEndpoint := publicEndpoint
	if signEndpoint == "" {
		signEndpoint = endpoint
	}
	presignClient := s3.NewFromConfig(opts, func(o *s3.Options) {
		o.UsePathStyle = cfg.UsePathStyle
		if signEndpoint != "" {
			o.BaseEndpoint = aws.String(signEndpoint)
		}
	})

	presignTTL := cfg.PresignTTL
	if presignTTL <= 0 {
		presignTTL = 15 * time.Minute
	}

	return &S3{
		client:     client,
		uploader:   transfermanager.New(client),
		presigner:  s3.NewPresignClient(presignClient),
		bucket:     cfg.Bucket,
		prefix:     normalizePrefix(cfg.Prefix),
		presignTTL: presignTTL,
	}, nil
}

func (s *S3) Presign(ctx context.Context, id string, ttl time.Duration) (string, time.Time, error) {
	key, err := sanitizeName(id)
	if err != nil {
		return "", time.Time{}, err
	}
	if ttl <= 0 {
		ttl = s.presignTTL
	}
	const maxPresignTTL = 7 * 24 * time.Hour
	if ttl > maxPresignTTL {
		ttl = maxPresignTTL
	}

	req, err := s.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(key)),
	}, func(o *s3.PresignOptions) {
		o.Expires = ttl
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("presign s3 object: %w", err)
	}
	return req.URL, time.Now().Add(ttl).UTC(), nil
}

func normalizeEndpoint(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" || strings.Contains(endpoint, "://") {
		return endpoint
	}
	return "http://" + endpoint
}

func normalizePrefix(prefix string) string {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return ""
	}
	return prefix + "/"
}

func (s *S3) key(id string) string {
	return s.prefix + id
}

func (s *S3) Put(ctx context.Context, _ string, name string, src io.Reader) (File, error) {
	key, err := sanitizeName(name)
	if err != nil {
		return File{}, err
	}
	size, err := readerSize(src)
	if err != nil {
		return File{}, err
	}

	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(key)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	meta := File{
		ID:          key,
		Name:        key,
		Size:        size,
		ContentType: contentType,
		CreatedAt:   time.Now().UTC(),
	}

	_, err = s.uploader.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(s.key(key)),
		Body:          src,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(contentType),
		Metadata: map[string]string{
			"name": base64.RawURLEncoding.EncodeToString([]byte(key)),
		},
	})
	if err != nil {
		return File{}, fmt.Errorf("upload object to s3: %w", err)
	}
	return meta, nil
}

// sanitizeName returns the object name used as the S3 key suffix. The API
// exposes that same name as the file id, so the presigned URL ends with the
// requested output_name. Path components are rejected to keep keys inside the
// configured prefix.
func sanitizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsRune(name, 0) {
		return "", ErrInvalidID
	}
	cleaned := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if cleaned != name || cleaned == "." || cleaned == ".." || cleaned == "/" || cleaned == "" {
		return "", ErrInvalidID
	}
	return cleaned, nil
}

func (s *S3) Open(ctx context.Context, id string) (io.ReadCloser, File, error) {
	key, err := sanitizeName(id)
	if err != nil {
		return nil, File{}, err
	}

	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(key)),
	})
	if err != nil {
		if isS3NotFound(err) {
			return nil, File{}, ErrNotFound
		}
		return nil, File{}, fmt.Errorf("get object from s3: %w", err)
	}

	return out.Body, s3File(key, out.Metadata, out.ContentType, out.ContentLength, out.LastModified), nil
}

func (s *S3) Stat(ctx context.Context, id string) (File, error) {
	key, err := sanitizeName(id)
	if err != nil {
		return File{}, err
	}

	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(key)),
	})
	if err != nil {
		if isS3NotFound(err) {
			return File{}, ErrNotFound
		}
		return File{}, fmt.Errorf("head object on s3: %w", err)
	}

	return s3File(key, out.Metadata, out.ContentType, out.ContentLength, out.LastModified), nil
}

func s3File(id string, metadata map[string]string, contentType *string, size *int64, modified *time.Time) File {
	name := id
	if encoded := metadata["name"]; encoded != "" {
		if decoded, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
			name = string(decoded)
		}
	}

	ct := aws.ToString(contentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	createdAt := time.Now().UTC()
	if modified != nil {
		createdAt = *modified
	}
	return File{
		ID:          id,
		Name:        name,
		Size:        aws.ToInt64(size),
		ContentType: ct,
		CreatedAt:   createdAt,
	}
}

func readerSize(src io.Reader) (int64, error) {
	if statter, ok := src.(interface{ Stat() (os.FileInfo, error) }); ok {
		info, err := statter.Stat()
		if err != nil {
			return 0, fmt.Errorf("stat upload source: %w", err)
		}
		return info.Size(), nil
	}
	if seeker, ok := src.(io.Seeker); ok {
		size, err := seeker.Seek(0, io.SeekEnd)
		if err != nil {
			return 0, fmt.Errorf("seek upload source: %w", err)
		}
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return 0, fmt.Errorf("seek upload source: %w", err)
		}
		return size, nil
	}
	return 0, errors.New("cannot determine upload size: source is not a file or seeker")
}

func isS3NotFound(err error) bool {
	var apiErr interface{ ErrorCode() string }
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NotFound", "404":
			return true
		}
	}
	var respErr interface{ HTTPStatusCode() int }
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == 404 {
		return true
	}
	return false
}
