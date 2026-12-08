package update

import (
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNewSkipsDevelopmentBuild(t *testing.T) {
	if installerName(runtime.GOOS, runtime.GOARCH) == "" {
		t.Skip("platform has no official installer")
	}
	previous := buildVersion
	t.Cleanup(func() { buildVersion = previous })

	buildVersion = "0.0.0\n"
	if New() != nil {
		t.Fatal("development build created an update client")
	}
	buildVersion = "0.0.1\n"
	if New() == nil {
		t.Fatal("release build did not create an update client")
	}
}

func TestDownloadRejectsBadInstallerAndReusesVerifiedCache(t *testing.T) {
	const expected = "verified installer"
	responses := make(chan string, 2)
	responses <- "tampered installer"
	responses <- expected
	close(responses)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := <-responses
		if !ok {
			t.Error("download requested for a verified cached installer")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	cache := t.TempDir()
	installer := &Installer{
		path: filepath.Join(cache, "installer.deb"), size: int64(len(expected)),
		digest: sha256.Sum256([]byte(expected)),
	}
	client := &Client{http: server.Client()}
	if err := client.download(t.Context(), installer, server.URL); err == nil {
		t.Fatal("download accepted an installer with the wrong checksum")
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Fatalf("failed download left files in cache: %v, %v", entries, err)
	}
	for range 2 {
		if err := client.download(t.Context(), installer, server.URL); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(installer.path, []byte("tampered installer"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := installer.Open(ctx); err == nil || err == context.Canceled {
		t.Fatalf("opening a tampered cache file should fail verification: %v", err)
	}
}
