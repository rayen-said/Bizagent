package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestZip(t *testing.T, binName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(binName)
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildTestTarGz(t *testing.T, binName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name: binName,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestCompareSemVerAndIsNewer(t *testing.T) {
	if !IsNewer("0.2.0", "v0.2.1") {
		t.Fatal("expected v0.2.1 newer than 0.2.0")
	}
	if !IsNewer("0.2.0-SNAPSHOT-abc", "v0.3.0") {
		t.Fatal("expected v0.3.0 newer than 0.2.0-SNAPSHOT")
	}
	if IsNewer("0.2.0", "v0.2.0") {
		t.Fatal("expected identical version not newer")
	}
	if IsNewer("0.3.0", "v0.2.9") {
		t.Fatal("expected older version not newer")
	}
}

func TestSelfUpdateZipChecksumVerifyAndDaemonWrapperUpdate(t *testing.T) {
	newBinContent := []byte("NEW-BIZAGENT-BINARY-V0.3.0")
	zipArchive := buildTestZip(t, "bizagent.exe", newBinContent)
	tarArchive := buildTestTarGz(t, "bizagent", []byte("NEW-LINUX-BINARY-V0.3.0"))

	checksums := sha256Hex(zipArchive) + "  bizagent_0.3.0_windows_amd64.zip\n" +
		sha256Hex(tarArchive) + "  bizagent_0.3.0_linux_amd64.tar.gz\n"

	var apiHits atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/rayen-said/Bizagent/releases/latest":
			apiHits.Add(1)
			rel := githubRelease{
				TagName: "v0.3.0",
				HTMLURL: "https://github.com/rayen-said/Bizagent/releases/tag/v0.3.0",
				Assets: []githubAsset{
					{Name: "bizagent_0.3.0_windows_amd64.zip", BrowserDownloadURL: srvURL + "/dl/win.zip"},
					{Name: "bizagent_0.3.0_linux_amd64.tar.gz", BrowserDownloadURL: srvURL + "/dl/linux.tar.gz"},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/dl/win.zip":
			_, _ = w.Write(zipArchive)
		case "/dl/linux.tar.gz":
			_, _ = w.Write(tarArchive)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	homeDir := t.TempDir()
	binDir := filepath.Join(homeDir, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	targetExe := filepath.Join(binDir, "bizagent.exe")
	_ = os.WriteFile(targetExe, []byte("OLD-BINARY-V0.2.0"), 0o755)

	// Seed an installer daemon wrapper pinning 0.2.0
	wrapperPath := filepath.Join(binDir, "bizagent-daemon.cmd")
	_ = os.WriteFile(wrapperPath, []byte("@echo off\nuvx --from bizagent-daemon==0.2.0 bizagent-daemon %*\n"), 0o755)

	u := &Updater{
		APIBaseURL:     srv.URL,
		Repo:           DefaultRepo,
		CurrentVersion: "0.2.0",
		GOOS:           "windows",
		GOARCH:         "amd64",
		HomeDir:        homeDir,
		TargetExePath:  targetExe,
		HTTPClient:     srv.Client(),
		Now:            time.Now,
	}

	// 1) Cached check hits API once, second cached call hits disk cache
	info1, err := u.CheckLatestCached(context.Background())
	if err != nil || !info1.UpdateAvailable || info1.LatestVersion != "0.3.0" {
		t.Fatalf("CheckLatestCached failed: (%+v, %v)", info1, err)
	}
	info2, err := u.CheckLatestCached(context.Background())
	if err != nil || !info2.UpdateAvailable || apiHits.Load() != 1 {
		t.Fatalf("expected 2nd CheckLatestCached to use cache (hits=%d): (%+v, %v)", apiHits.Load(), info2, err)
	}

	// 2) SelfUpdate replaces binary atomically, verifies SHA-256, and updates wrapper
	res, err := u.SelfUpdate(context.Background(), "")
	if err != nil {
		t.Fatalf("SelfUpdate windows zip failed: %v", err)
	}
	if !res.Updated || !res.ChecksumVerified || !res.DaemonWrapperFixed {
		t.Fatalf("unexpected SelfUpdate result: %+v", res)
	}
	gotBin, err := os.ReadFile(targetExe)
	if err != nil || !bytes.Equal(gotBin, newBinContent) {
		t.Fatalf("target binary not replaced: got=%q err=%v", string(gotBin), err)
	}
	gotWrapper, _ := os.ReadFile(wrapperPath)
	if !strings.Contains(string(gotWrapper), "bizagent-daemon>=0.3.0") {
		t.Fatalf("expected daemon wrapper updated to >=0.3.0, got:\n%s", string(gotWrapper))
	}

	// 3) Verify tar.gz extraction path for Linux
	linuxTarget := filepath.Join(binDir, "bizagent")
	_ = os.WriteFile(linuxTarget, []byte("OLD-LINUX"), 0o755)
	uLinux := &Updater{
		APIBaseURL:     srv.URL,
		Repo:           DefaultRepo,
		CurrentVersion: "0.2.0",
		GOOS:           "linux",
		GOARCH:         "amd64",
		HomeDir:        homeDir,
		TargetExePath:  linuxTarget,
		HTTPClient:     srv.Client(),
	}
	resLinux, err := uLinux.SelfUpdate(context.Background(), "")
	if err != nil || !resLinux.Updated || !resLinux.ChecksumVerified {
		t.Fatalf("SelfUpdate linux tar.gz failed: (%+v, %v)", resLinux, err)
	}
	gotLinux, _ := os.ReadFile(linuxTarget)
	if string(gotLinux) != "NEW-LINUX-BINARY-V0.3.0" {
		t.Fatalf("unexpected linux binary: %q", string(gotLinux))
	}
}

func TestSelfUpdateRejectsTamperedChecksumWithoutModifyingBinary(t *testing.T) {
	zipArchive := buildTestZip(t, "bizagent.exe", []byte("MALICIOUS-BINARY"))
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/rayen-said/Bizagent/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.3.0",
				Assets: []githubAsset{
					{Name: "bizagent_0.3.0_windows_amd64.zip", BrowserDownloadURL: srvURL + "/dl/win.zip"},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			})
		case "/dl/win.zip":
			_, _ = w.Write(zipArchive)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte("0000000000000000000000000000000000000000000000000000000000000000  bizagent_0.3.0_windows_amd64.zip\n"))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	targetExe := filepath.Join(t.TempDir(), "bizagent.exe")
	_ = os.WriteFile(targetExe, []byte("ORIGINAL-GOOD-BINARY"), 0o755)

	u := &Updater{
		APIBaseURL:     srv.URL,
		Repo:           DefaultRepo,
		CurrentVersion: "0.2.0",
		GOOS:           "windows",
		GOARCH:         "amd64",
		TargetExePath:  targetExe,
		HTTPClient:     srv.Client(),
	}
	_, err := u.SelfUpdate(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "SHA-256 checksum mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}
	got, _ := os.ReadFile(targetExe)
	if string(got) != "ORIGINAL-GOOD-BINARY" {
		t.Fatalf("original binary was modified on failed checksum: %q", string(got))
	}
}
