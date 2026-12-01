// Package storage keeps file bytes (PRD AST-1): a local directory or an
// S3-compatible bucket, chosen per file by its `storage` location name.
// Rows in tsuzuri_files describe the bytes; keys here are opaque
// (`<file id>`), never user-supplied paths.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// ErrNotFound: the object doesn't exist.
var ErrNotFound = errors.New("storage: object not found")

// Object is an open object: seekable, so HTTP range requests work.
type Object interface {
	io.ReadSeekCloser
}

// Info describes a stored object.
type Info struct {
	Size     int64
	Modified time.Time
}

// Driver stores and serves bytes.
type Driver interface {
	// Put writes the object; it returns the size and sha-256 (hex).
	Put(ctx context.Context, key string, r io.Reader) (int64, string, error)
	Open(ctx context.Context, key string) (Object, Info, error)
	Delete(ctx context.Context, key string) error
}

// Locations are the configured drivers by name ("local", "s3", …).
type Locations struct {
	Default string
	drivers map[string]Driver
}

func (l *Locations) Get(name string) (Driver, error) {
	if d, ok := l.drivers[name]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("storage location %q isn't configured", name)
}

func (l *Locations) Names() []string {
	out := make([]string, 0, len(l.drivers))
	for k := range l.drivers {
		out = append(out, k)
	}
	return out
}

// New builds the locations: "local" under dir always; "s3" when
// STORAGE_S3_BUCKET is set. STORAGE_DEFAULT picks where uploads go.
func New(dir string, env func(string) string) (*Locations, error) {
	local, err := NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		return nil, err
	}
	l := &Locations{Default: "local", drivers: map[string]Driver{"local": local}}
	if bucket := env("STORAGE_S3_BUCKET"); bucket != "" {
		s3, err := NewS3(S3Config{
			Endpoint: env("STORAGE_S3_ENDPOINT"), Bucket: bucket, Region: env("STORAGE_S3_REGION"),
			AccessKey: env("STORAGE_S3_ACCESS_KEY"), SecretKey: env("STORAGE_S3_SECRET_KEY"),
			Prefix: env("STORAGE_S3_PREFIX"), Insecure: env("STORAGE_S3_INSECURE") == "true",
		})
		if err != nil {
			return nil, err
		}
		if env("STORAGE_S3_CREATE_BUCKET") == "true" {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := s3.EnsureBucket(ctx); err != nil {
				return nil, fmt.Errorf("create bucket %s: %w", bucket, err)
			}
		}
		l.drivers["s3"] = s3
	}
	if d := env("STORAGE_DEFAULT"); d != "" {
		if _, ok := l.drivers[d]; !ok {
			return nil, fmt.Errorf("STORAGE_DEFAULT %q isn't a configured location", d)
		}
		l.Default = d
	}
	return l, nil
}

// For tests and tools: locations from explicit drivers.
func With(def string, drivers map[string]Driver) *Locations {
	return &Locations{Default: def, drivers: drivers}
}

func validKey(key string) error {
	if key == "" || strings.ContainsAny(key, "/\\") || strings.HasPrefix(key, ".") {
		return fmt.Errorf("storage: invalid key %q", key)
	}
	return nil
}

// ---------------------------------------------------------------- local

// Local stores objects as files in one directory, through os.Root so no
// key can escape it.
type Local struct{ root *os.Root }

func NewLocal(dir string) (*Local, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Local{root}, nil
}

func (l *Local) Put(ctx context.Context, key string, r io.Reader) (int64, string, error) {
	if err := validKey(key); err != nil {
		return 0, "", err
	}
	tmp := ".tmp-" + key
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), ctxReader{ctx, r})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = l.root.Remove(tmp)
		return 0, "", err
	}
	if err := l.root.Rename(tmp, key); err != nil {
		_ = l.root.Remove(tmp)
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func (l *Local) Open(_ context.Context, key string) (Object, Info, error) {
	if err := validKey(key); err != nil {
		return nil, Info{}, err
	}
	f, err := l.root.Open(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, Info{}, err
	}
	return f, Info{Size: st.Size(), Modified: st.ModTime()}, nil
}

func (l *Local) Delete(_ context.Context, key string) error {
	if err := validKey(key); err != nil {
		return err
	}
	err := l.root.Remove(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ---------------------------------------------------------------- s3

type S3Config struct {
	Endpoint, Bucket, Region, AccessKey, SecretKey, Prefix string
	Insecure                                               bool // plain http (MinIO in development)
}

// S3 stores objects in a bucket under an optional prefix. Bytes are always
// served through Tsuzuri, never by redirecting to the bucket (AST-6).
type S3 struct {
	c      *minio.Client
	bucket string
	prefix string
}

func NewS3(cfg S3Config) (*S3, error) {
	endpoint := strings.TrimPrefix(strings.TrimPrefix(cfg.Endpoint, "https://"), "http://")
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	}
	c, err := minio.New(endpoint, &minio.Options{
		Creds: credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""), Secure: !cfg.Insecure, Region: cfg.Region,
	})
	if err != nil {
		return nil, err
	}
	prefix := strings.Trim(cfg.Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	return &S3{c: c, bucket: cfg.Bucket, prefix: prefix}, nil
}

const s3PartSize = 16 << 20

func (s *S3) Put(ctx context.Context, key string, r io.Reader) (int64, string, error) {
	if err := validKey(key); err != nil {
		return 0, "", err
	}
	h := sha256.New()
	// The length isn't known up front. Without a part size the client
	// buffers ~537 MiB per upload (sized for a 5 TiB object), which runs a
	// small container out of memory; 16 MiB parts still allow 160 GB.
	info, err := s.c.PutObject(ctx, s.bucket, s.prefix+key, io.TeeReader(r, h), -1,
		minio.PutObjectOptions{ContentType: "application/octet-stream", PartSize: s3PartSize})
	if err != nil {
		return 0, "", err
	}
	return info.Size, hex.EncodeToString(h.Sum(nil)), nil
}

func (s *S3) Open(ctx context.Context, key string) (Object, Info, error) {
	if err := validKey(key); err != nil {
		return nil, Info{}, err
	}
	obj, err := s.c.GetObject(ctx, s.bucket, s.prefix+key, minio.GetObjectOptions{})
	if err != nil {
		return nil, Info{}, err
	}
	st, err := obj.Stat()
	if err != nil {
		obj.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, Info{}, ErrNotFound
		}
		return nil, Info{}, err
	}
	return obj, Info{Size: st.Size, Modified: st.LastModified}, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	if err := validKey(key); err != nil {
		return err
	}
	return s.c.RemoveObject(ctx, s.bucket, s.prefix+key, minio.RemoveObjectOptions{})
}

// EnsureBucket creates the bucket when missing (development and CI).
func (s *S3) EnsureBucket(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err != nil || ok {
		return err
	}
	return s.c.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{})
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
