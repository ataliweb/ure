package cas

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
)

func TestS3SetRetention(t *testing.T) {
	current, puts, status := "", 0, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.URL.Query()["retention"]; !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.Method == http.MethodGet {
			if current == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprintf(w, `<Retention xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Mode>COMPLIANCE</Mode><RetainUntilDate>%s</RetainUntilDate></Retention>`, current)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "<Mode>COMPLIANCE</Mode>") || r.Header.Get("Content-MD5") == "" {
			t.Errorf("bad retention request: %s %v", body, r.Header)
		}
		puts++
		w.WriteHeader(status)
	}))
	defer srv.Close()

	open := func(mode string) *S3Store {
		codec, err := NewCodec(CompressionNone, nil)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewS3Store(config.S3Config{Endpoint: srv.URL, Region: "us-east-1", Bucket: "b", AccessKeyID: "k",
			SecretAccessKey: "s", ForcePathStyle: true, ObjectLockMode: mode}, codec)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	ctx, until := context.Background(), time.Now().Add(48*time.Hour)
	digest, _ := crypto.DigestBytes(crypto.HashSHA256, []byte("x"))
	s := open("COMPLIANCE")

	if err := s.SetRetention(ctx, digest, until, ""); err != nil || puts != 1 {
		t.Fatalf("puts=%d err=%v", puts, err)
	}
	current = until.Add(time.Hour).UTC().Format(time.RFC3339) // a longer lock must not be shortened
	if err := s.SetRetention(ctx, digest, until, ""); err != nil || puts != 1 {
		t.Fatalf("puts=%d err=%v", puts, err)
	}
	current, status = "", http.StatusForbidden // a refused lock must not be reported as success
	if err := s.SetRetention(ctx, digest, until, ""); err == nil {
		t.Fatal("expected an error")
	}
	puts = 0
	if err := open("").SetRetention(ctx, digest, until, ""); err != nil || puts != 0 {
		t.Fatalf("puts=%d err=%v", puts, err)
	}
}
