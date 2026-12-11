// Package snapshot uploads immutable shard files to an S3-compatible object
// store. The reference deployment uses MinIO, but any S3 endpoint works.
package snapshot

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Options configures an S3-compatible snapshot store.
type Options struct {
	Endpoint  string // host[:port], e.g. minio:9000
	AccessKey string
	SecretKey string
	Bucket    string
	Region    string
	UseSSL    bool
}

// Store is a thin wrapper over an S3 bucket.
type Store struct {
	client *minio.Client
	bucket string
}

// Uploader is the subset of Store used by the coordinator. It exists so tests
// can substitute an in-memory implementation.
type Uploader interface {
	EnsureBucket(context.Context) error
	UploadFile(context.Context, string, string) (int64, error)
	UploadBytes(context.Context, string, []byte, string) error
	UploadDir(context.Context, string, string) (int, int64, error)
	ListPrefix(context.Context, string) ([]string, error)
	ReadObject(context.Context, string) ([]byte, error)
	Prefixes(context.Context, string) ([]string, error)
	Bucket() string
}

// New builds a snapshot store. It does not contact the server; call
// EnsureBucket before the first upload.
func New(opts Options) (*Store, error) {
	endpoint := strings.TrimSpace(opts.Endpoint)
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimPrefix(endpoint, "https://")
	if endpoint == "" || opts.Bucket == "" {
		return nil, fmt.Errorf("snapshot: endpoint and bucket are required")
	}
	region := opts.Region
	if region == "" {
		region = "us-east-1"
	}
	c, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(opts.AccessKey, opts.SecretKey, ""),
		Secure: opts.UseSSL,
		Region: region,
	})
	if err != nil {
		return nil, err
	}
	return &Store{client: c, bucket: opts.Bucket}, nil
}

// Bucket returns the configured bucket name.
func (s *Store) Bucket() string { return s.bucket }

// EnsureBucket creates the bucket when it does not exist yet.
func (s *Store) EnsureBucket(ctx context.Context) error {
	ok, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{})
}

// UploadFile stores the local file at key and returns its size in bytes.
func (s *Store) UploadFile(ctx context.Context, key, path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	_, err = s.client.PutObject(ctx, s.bucket, filepath.ToSlash(key), f, info.Size(), minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	return info.Size(), err
}

// UploadBytes stores an in-memory object.
func (s *Store) UploadBytes(ctx context.Context, key string, data []byte, contentType string) error {
	_, err := s.client.PutObject(ctx, s.bucket, filepath.ToSlash(key), strings.NewReader(string(data)), int64(len(data)), minio.PutObjectOptions{ContentType: contentType})
	return err
}

// ListPrefix returns object keys below prefix, sorted.
func (s *Store) ListPrefix(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		keys = append(keys, obj.Key)
	}
	sort.Strings(keys)
	return keys, nil
}

// ReadObject returns the object contents at key.
func (s *Store) ReadObject(ctx context.Context, key string) ([]byte, error) {
	r, err := s.client.GetObject(ctx, s.bucket, filepath.ToSlash(key), minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// Prefixes returns the distinct first path segments below prefix.
func (s *Store) Prefixes(ctx context.Context, prefix string) ([]string, error) {
	keys, err := s.ListPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		rest := strings.TrimPrefix(k, prefix)
		if rest == "" {
			continue
		}
		if i := strings.IndexByte(rest, '/'); i > 0 {
			rest = rest[:i]
		}
		if rest != "" && !seen[rest] {
			seen[rest] = true
			out = append(out, rest)
		}
	}
	sort.Strings(out)
	return out, nil
}

// UploadDir walks dir and uploads every regular file under prefix/rel. It
// returns the number of files and total bytes uploaded.
func (s *Store) UploadDir(ctx context.Context, dir, prefix string) (int, int64, error) {
	var files int
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		n, err := s.UploadFile(ctx, prefix+"/"+filepath.ToSlash(rel), path)
		if err != nil {
			return err
		}
		files++
		total += n
		return nil
	})
	return files, total, err
}
