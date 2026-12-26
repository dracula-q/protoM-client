package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUpdaterRejectsNonLoopbackPlainHTTPByDefault(t *testing.T) {
	c := NewChecker("", "http://updates.example/manifest.json", nil)
	_, err := c.Check(context.Background(), "1.0.0")
	if err == nil || !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL for non-loopback http endpoint, got: %v", err)
	}
}

func TestUpdaterRejectsIncompatibleTopLevelAsset(t *testing.T) {
	wrongAsset := "protom-gui-windows-amd64.exe"
	if runtime.GOOS == "windows" {
		wrongAsset = "protom-gui-linux-amd64.tar.gz"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"version":"9.9.9",
			"asset_name":"` + wrongAsset + `",
			"asset_url":"http://127.0.0.1/` + wrongAsset + `",
			"checksums_url":"http://127.0.0.1/SHA256SUMS"
		}`))
	}))
	defer srv.Close()

	c := NewChecker("", srv.URL, srv.Client())
	info, err := c.Check(context.Background(), "1.0.0")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if info.AssetURL != "" || info.AssetName != "" {
		t.Fatalf("incompatible top-level asset should be ignored, got name=%q url=%q", info.AssetName, info.AssetURL)
	}
}

func TestExtractFromZipSkipsSymlinks(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Add a symlink entry named protom-gui pointing outside.
	hdr := &zip.FileHeader{Name: "protom-gui", Method: zip.Store}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("/etc/passwd")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	zipPath := filepath.Join(dir, "evil.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	outFile, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	if err := extractFromZip(zipPath, "protom-gui", outFile); err == nil {
		t.Fatal("expected extractFromZip to skip symlink entry and fail when no regular binary exists")
	}
	st, err := outFile.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 0 {
		t.Fatalf("expected 0 bytes written from symlink zip entry, got %d", st.Size())
	}
}
