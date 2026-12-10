package shared

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// r2_test.go - unit tests for the R2 helpers that can run
// without a real R2 endpoint: constructor validation and
// the key/prefix guards. r2_delete_prefix_test.go already
// covers DeletePrefix's three guards; here we cover
// NewR2Client validation, HeadObject/Get/Delete/Download/
// Upload key validation, and the mapR2Error NotFound
// translation.

func TestNewR2Client_RejectsEmptyConfig(t *testing.T) {
	base := R2Config{
		AccountID:       "acct",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		Bucket:          "bucket",
		Endpoint:        "https://example.com",
	}
	cases := []struct {
		name  string
		mutfn func(*R2Config)
	}{
		{"empty account id", func(c *R2Config) { c.AccountID = "" }},
		{"empty access key id", func(c *R2Config) { c.AccessKeyID = "" }},
		{"empty secret", func(c *R2Config) { c.SecretAccessKey = "" }},
		{"empty bucket", func(c *R2Config) { c.Bucket = "" }},
		{"empty endpoint", func(c *R2Config) { c.Endpoint = "" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := base
			c.mutfn(&cfg)
			_, err := NewR2Client(t.Context(), cfg)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), "NewR2Client") {
				t.Errorf("error should name NewR2Client, got %q", err.Error())
			}
		})
	}
}

func TestR2KeyGuards(t *testing.T) {
	// All of these methods must reject an empty key before
	// touching the (nil) SDK client - a nil client means a
	// validation miss would panic instead of returning an
	// error, so reaching the panic proves the guard failed.
	c := &R2Client{client: nil, bucket: "irrelevant"}

	t.Run("HeadObject empty key", func(t *testing.T) {
		if _, err := c.HeadObject(t.Context(), ""); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("GetObject empty key", func(t *testing.T) {
		if _, err := c.GetObject(t.Context(), "", 1024); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("Download empty key", func(t *testing.T) {
		if err := c.Download(t.Context(), "", "/tmp/x"); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("Download empty dest", func(t *testing.T) {
		if err := c.Download(t.Context(), "uploads/u/v.bin", ""); err == nil {
			t.Error("expected error for empty destPath")
		}
	})
	t.Run("UploadFile empty key", func(t *testing.T) {
		if err := c.UploadFile(t.Context(), "", "/tmp/x", "video/mp4"); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("UploadFile empty path", func(t *testing.T) {
		if err := c.UploadFile(t.Context(), "uploads/u/v.bin", "", "video/mp4"); err == nil {
			t.Error("expected error for empty filePath")
		}
	})
	t.Run("PresignPut empty key", func(t *testing.T) {
		if _, err := c.PresignPut(t.Context(), "", "video/mp4", time.Minute); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("PresignPut zero expiry", func(t *testing.T) {
		if _, err := c.PresignPut(t.Context(), "uploads/u/v.bin", "video/mp4", 0); err == nil {
			t.Error("expected error for zero expiry")
		}
	})
	t.Run("PresignGet empty key", func(t *testing.T) {
		if _, err := c.PresignGet(t.Context(), "", time.Minute); err == nil {
			t.Error("expected error for empty key")
		}
	})
	t.Run("PresignGet zero expiry", func(t *testing.T) {
		if _, err := c.PresignGet(t.Context(), "uploads/u/v.bin", 0); err == nil {
			t.Error("expected error for zero expiry")
		}
	})
	t.Run("PresignGetAttachment guards", func(t *testing.T) {
		if _, err := c.PresignGetAttachment(t.Context(), "", "f.mp4", "video/mp4", time.Minute); err == nil {
			t.Error("expected error for empty key")
		}
		if _, err := c.PresignGetAttachment(t.Context(), "downloads/v/video.mp4", "", "video/mp4", time.Minute); err == nil {
			t.Error("expected error for empty filename")
		}
		if _, err := c.PresignGetAttachment(t.Context(), "downloads/v/video.mp4", "f.mp4", "", time.Minute); err == nil {
			t.Error("expected error for empty content type")
		}
		if _, err := c.PresignGetAttachment(t.Context(), "downloads/v/video.mp4", "f.mp4", "video/mp4", 0); err == nil {
			t.Error("expected error for zero expiry")
		}
	})
}

func TestPresignGetAttachmentSignsResponseOverrides(t *testing.T) {
	c, err := NewR2Client(t.Context(), R2Config{
		AccountID: "acct", AccessKeyID: "key", SecretAccessKey: "secret",
		Bucket: "bucket", Endpoint: "http://localhost:9000",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.PresignGetAttachment(t.Context(),
		"downloads/v/video.mp4", "Judul-aman-12345678.mp4", "video/mp4", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if got := q.Get("response-content-disposition"); got != `attachment; filename="Judul-aman-12345678.mp4"` {
		t.Errorf("response-content-disposition = %q", got)
	}
	if got := q.Get("response-content-type"); got != "video/mp4" {
		t.Errorf("response-content-type = %q", got)
	}
	if q.Get("X-Amz-Signature") == "" {
		t.Error("presigned URL is missing X-Amz-Signature")
	}
}

func TestAttachmentDisposition(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"ascii unchanged", "Judul-aman-12345678.mp4", `attachment; filename="Judul-aman-12345678.mp4"`},
		{"accents", "Résumé-12345678.mp4", `attachment; filename="R-sum-12345678.mp4"; filename*=UTF-8''R%C3%A9sum%C3%A9-12345678.mp4`},
		{"cjk gets safe ascii fallback", "猫の動画-12345678.mp4", `attachment; filename="video-12345678.mp4"; filename*=UTF-8''%E7%8C%AB%E3%81%AE%E5%8B%95%E7%94%BB-12345678.mp4`},
		{"quotes never reach header", `a"b`, `attachment; filename="a-b"; filename*=UTF-8''a%22b`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := attachmentDisposition(tc.in); got != tc.want {
				t.Errorf("attachmentDisposition(%q)\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestPresignPutSizedSignsContentLength(t *testing.T) {
	c, err := NewR2Client(t.Context(), R2Config{
		AccountID: "acct", AccessKeyID: "key", SecretAccessKey: "secret",
		Bucket: "bucket", Endpoint: "http://localhost:9000",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.PresignPutSized(t.Context(), "marketplace/listings/photo.png", "image/png", 12345, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if signed := u.Query().Get("X-Amz-SignedHeaders"); !strings.Contains(signed, "content-length") {
		t.Fatalf("signed headers = %q, want content-length", signed)
	}
	if _, err := c.PresignPutSized(t.Context(), "k", "image/png", 0, time.Minute); err == nil {
		t.Fatal("zero size must be rejected")
	}
}

func TestMapR2Error_NotFoundBecomesSentinel(t *testing.T) {
	// mapR2Error is unexported; the only observable surface
	// without a real endpoint is via a fake smithy APIError.
	// We exercise the code switch directly through the
	// exported sentinel behaviour instead: isNotFoundErr
	// matches the S3/R2 "missing object" codes.
	for _, code := range []string{"NoSuchKey", "NotFound", "404"} {
		if !isNotFoundErr(code) {
			t.Errorf("isNotFoundErr(%q) should be true", code)
		}
	}
	for _, code := range []string{"", "AccessDenied", "InternalError", "noSuchKey"} {
		if isNotFoundErr(code) {
			t.Errorf("isNotFoundErr(%q) should be false", code)
		}
	}
	// The NotFound sentinel must remain errors.Is-matchable
	// so handlers keep mapping R2 misses to 404.
	if !errors.Is(Wrap(ErrNotFound, "HeadObject uploads/u/v"), ErrNotFound) {
		t.Error("ErrNotFound must stay matchable through Wrap")
	}
}
