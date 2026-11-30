package shared

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDeleteObjectsBatchesS3Limit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/test-bucket" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></DeleteResult>`)
	}))
	defer server.Close()

	client, err := NewR2Client(context.Background(), R2Config{
		AccountID: "test", AccessKeyID: "test", SecretAccessKey: "test",
		Bucket: "test-bucket", Endpoint: server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 1001)
	for i := range keys {
		keys[i] = fmt.Sprintf("marketplace/listings/image-%04d.jpg", i)
	}
	if err := client.DeleteObjects(context.Background(), keys); err != nil {
		t.Fatalf("DeleteObjects: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("DeleteObjects requests = %d, want 2", got)
	}
}
