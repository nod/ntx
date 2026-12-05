package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
)

// fakeS3 starts an in-process S3 server holding one bucket, "test", and
// returns its endpoint URL.
func fakeS3(t *testing.T) string {
	t.Helper()
	backend := s3mem.New()
	if err := backend.CreateBucket("test"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gofakes3.New(backend).Server())
	t.Cleanup(srv.Close)
	return srv.URL
}

func newTestS3(t *testing.T, cfg S3Config) *S3 {
	t.Helper()
	s, err := NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fakeConfig(endpoint string) S3Config {
	return S3Config{Endpoint: endpoint, Region: "auto", Bucket: "test", AccessKeyID: "k", SecretAccessKey: "s", PathStyle: true}
}

func TestS3Contract(t *testing.T) {
	testStore(t, newTestS3(t, fakeConfig(fakeS3(t))))
}

func TestS3Prefix(t *testing.T) {
	endpoint := fakeS3(t)
	pc := fakeConfig(endpoint)
	pc.Prefix = "ntx/"
	p := newTestS3(t, pc)
	q := newTestS3(t, fakeConfig(endpoint))
	ctx := context.Background()
	k := "a/0123456789abcdef-cat.jpg"

	if err := p.Put(ctx, k, bytes.NewReader([]byte("x")), 1, "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	if keys := list(t, q, "a/"); len(keys) != 0 {
		t.Errorf("unprefixed store lists %q, want none", keys)
	}
	if keys := list(t, p, "a/"); !slices.Equal(keys, []string{k}) {
		t.Errorf("prefixed store lists %q, want [%q]", keys, k)
	}
	if _, err := q.Open(ctx, k); !errors.Is(err, ErrNotFound) {
		t.Errorf("unprefixed Open = %v, want ErrNotFound", err)
	}
}

func TestS3CheckMissingBucket(t *testing.T) {
	endpoint := fakeS3(t)
	cfg := fakeConfig(endpoint)
	cfg.Bucket = "nope"
	err := newTestS3(t, cfg).Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("Check with a missing bucket = %v, want an error naming it", err)
	}
	if err := newTestS3(t, fakeConfig(endpoint)).Check(context.Background()); err != nil {
		t.Errorf("Check = %v", err)
	}
}

func TestNewS3RejectsBadEndpoint(t *testing.T) {
	for _, ep := range []string{"localhost:9000", "ftp://x", "http://x/path", ""} {
		cfg := fakeConfig(ep)
		if _, err := NewS3(cfg); err == nil {
			t.Errorf("NewS3 with endpoint %q succeeded", ep)
		}
	}
}

// TestS3RealEndpoint runs the contract against a real server (e.g. MinIO)
// when NTX_TEST_S3_ENDPOINT is set.
func TestS3RealEndpoint(t *testing.T) {
	endpoint := os.Getenv("NTX_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("NTX_TEST_S3_ENDPOINT not set")
	}
	var b [4]byte
	rand.Read(b[:])
	s := newTestS3(t, S3Config{
		Endpoint:        endpoint,
		Region:          "auto",
		Bucket:          os.Getenv("NTX_TEST_S3_BUCKET"),
		Prefix:          "ntxtest-" + hex.EncodeToString(b[:]) + "/",
		AccessKeyID:     os.Getenv("NTX_TEST_S3_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("NTX_TEST_S3_SECRET_ACCESS_KEY"),
		PathStyle:       true,
	})
	t.Cleanup(func() {
		s.DeletePrefix(context.Background(), "a/")
		s.DeletePrefix(context.Background(), "b/")
	})
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	testStore(t, s)
}
