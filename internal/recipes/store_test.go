package recipes

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// storeConformance checks a FileStore implementation's contract.
func storeConformance(t *testing.T, store FileStore) {
	ctx := context.Background()
	id := uuid.NewString()
	data := []byte("\x89PNG\r\n\x1a\n-some-image-bytes")

	if err := store.Put(ctx, id, "image/png", data); err != nil {
		t.Fatalf("put: %v", err)
	}
	r, err := store.Open(ctx, id)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, data) {
		t.Fatalf("read back %q", got)
	}
	// http.ServeContent needs Seek (range requests, size detection).
	if n, err := r.Seek(0, io.SeekEnd); err != nil || n != int64(len(data)) {
		t.Fatalf("seek end: %d %v", n, err)
	}
	r.Seek(10, io.SeekStart)
	tail, _ := io.ReadAll(r)
	if !bytes.Equal(tail, data[10:]) {
		t.Fatalf("seek+read: %q", tail)
	}
	r.Close()

	if err := store.Remove(ctx, id); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := store.Open(ctx, id); err == nil {
		t.Fatal("open after remove should fail")
	}
	if err := store.Remove(ctx, id); err != nil {
		t.Fatalf("removing a missing object should be a no-op, got %v", err)
	}
	for _, bad := range []string{"../etc/passwd", "a/b", "", "not-a-uuid"} {
		if err := store.Put(ctx, bad, "image/png", data); err == nil {
			t.Errorf("put with id %q should be rejected", bad)
		}
	}
}

func TestDirStoreConformance(t *testing.T) {
	storeConformance(t, &DirStore{Dir: t.TempDir()})
}

// TestS3StoreConformance runs against a real S3 API when
// RECIPES_TEST_S3_ENDPOINT (host:port) is set, e.g. a local MinIO:
//
//	docker run -p 9000:9000 -e MINIO_ROOT_USER=test -e MINIO_ROOT_PASSWORD=testtest123 minio/minio server /data
//	RECIPES_TEST_S3_ENDPOINT=localhost:9000 RECIPES_TEST_S3_ACCESS_KEY=test RECIPES_TEST_S3_SECRET_KEY=testtest123 go test ./internal/recipes/ -run S3
func TestS3StoreConformance(t *testing.T) {
	endpoint := os.Getenv("RECIPES_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("RECIPES_TEST_S3_ENDPOINT not set")
	}
	ctx := context.Background()
	access, secret := os.Getenv("RECIPES_TEST_S3_ACCESS_KEY"), os.Getenv("RECIPES_TEST_S3_SECRET_KEY")
	bucket := "recipes-test-" + uuid.NewString()[:8]
	admin, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(access, secret, ""), BucketLookup: minio.BucketLookupPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.RemoveBucket(ctx, bucket) })

	if _, err := NewS3Store(ctx, S3Config{Endpoint: endpoint, Bucket: "does-not-exist-" + bucket, AccessKey: access, SecretKey: secret, Region: "us-east-1"}); err == nil {
		t.Fatal("missing bucket should fail at startup")
	}
	store, err := NewS3Store(ctx, S3Config{Endpoint: endpoint, Bucket: bucket, AccessKey: access, SecretKey: secret, Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	storeConformance(t, store)
}
