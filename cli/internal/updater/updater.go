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
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hermes/bizagent/cli/internal/version"
)

const (
	DefaultRepo       = "rayen-said/Bizagent"
	DefaultAPIBaseURL = "https://api.github.com"
	DefaultCheckTTL   = 24 * time.Hour
)

// ReleaseInfo summarizes the latest (or requested) GitHub Release and matched platform asset.
type ReleaseInfo struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	TagName         string `json:"tag_name"`
	ReleaseURL      string `json:"release_url"`
	AssetName       string `json:"asset_name"`
	AssetURL        string `json:"asset_url"`
	ChecksumsURL    string `json:"checksums_url,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	CheckedAt       string `json:"checked_at"`
}

// UpdateResult summarizes the outcome of a SelfUpdate call.
type UpdateResult struct {
	Info               ReleaseInfo `json:"info"`
	Updated            bool        `json:"updated"`
	ChecksumVerified   bool        `json:"checksum_verified"`
	BinaryPath         string      `json:"binary_path"`
	DaemonWrapperFixed bool        `json:"daemon_wrapper_updated"`
	Message            string      `json:"message"`
}

// Updater checks GitHub Releases and atomically self-updates the bizagent binary.
type Updater struct {
	APIBaseURL     string
	Repo           string
	CurrentVersion string
	GOOS           string
	GOARCH         string
	HomeDir        string
	TargetExePath  string
	CheckTTL       time.Duration
	HTTPClient     *http.Client
	Now            func() time.Time
}

// New constructs an Updater targeting rayen-said/Bizagent for the current OS/arch.
func New(homeDir string) *Updater {
	repo := strings.TrimSpace(os.Getenv("BIZAGENT_UPDATE_REPO"))
	if repo == "" {
		repo = DefaultRepo
	}
	return &Updater{
		APIBaseURL:     DefaultAPIBaseURL,
		Repo:           repo,
		CurrentVersion: version.Version,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		HomeDir:        homeDir,
		CheckTTL:       DefaultCheckTTL,
		HTTPClient:     &http.Client{Timeout: 60 * time.Second},
		Now:            time.Now,
	}
}

// CleanupOldBinary removes any leftover `<exe>.old` file from a prior Windows self-update.
func CleanupOldBinary(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		p, err := os.Executable()
		if err != nil {
			return
		}
		exePath = p
	}
	_ = os.Remove(exePath + ".old")
}

// CompareSemVer compares two semantic version strings (ignoring leading 'v' and pre-release suffixes).
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemVer(a, b string) int {
	pa := parseSemVer(a)
	pb := parseSemVer(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

// IsNewer reports whether latest is strictly newer than current.
func IsNewer(current, latest string) bool {
	if strings.TrimSpace(latest) == "" {
		return false
	}
	return CompareSemVer(current, latest) < 0
}

func parseSemVer(raw string) [3]int {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err == nil && n >= 0 {
			out[i] = n
		}
	}
	return out
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (u *Updater) httpClient() *http.Client {
	if u.HTTPClient != nil {
		return u.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *Updater) cachePath() string {
	if strings.TrimSpace(u.HomeDir) == "" {
		return ""
	}
	return filepath.Join(u.HomeDir, "cache", "update_check.json")
}

// CheckLatest fetches the latest (or explicit tag) release metadata from GitHub Releases.
func (u *Updater) CheckLatest(ctx context.Context, tag string) (*ReleaseInfo, error) {
	base := strings.TrimRight(u.APIBaseURL, "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	repo := strings.TrimSpace(u.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	if t := strings.TrimSpace(tag); t != "" {
		if !strings.HasPrefix(t, "v") {
			t = "v" + t
		}
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", base, repo, t)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "bizagent-updater/"+u.CurrentVersion)
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := u.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub Releases API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var rel githubRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return nil, fmt.Errorf("decode GitHub release JSON: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, fmt.Errorf("GitHub release missing tag_name")
	}

	goos := u.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := u.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	assetName, assetURL, checksumsURL := matchReleaseAssets(rel.Assets, goos, goarch)
	latestVer := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	curVer := strings.TrimPrefix(strings.TrimSpace(u.CurrentVersion), "v")

	info := &ReleaseInfo{
		CurrentVersion:  curVer,
		LatestVersion:   latestVer,
		TagName:         strings.TrimSpace(rel.TagName),
		ReleaseURL:      rel.HTMLURL,
		AssetName:       assetName,
		AssetURL:        assetURL,
		ChecksumsURL:    checksumsURL,
		UpdateAvailable: IsNewer(curVer, latestVer),
		CheckedAt:       u.now().UTC().Format(time.RFC3339),
	}
	u.writeCache(info)
	return info, nil
}

// CheckLatestCached returns a 24h-cached release check or performs a quick 3-second lookup.
func (u *Updater) CheckLatestCached(ctx context.Context) (*ReleaseInfo, error) {
	ttl := u.CheckTTL
	if ttl <= 0 {
		ttl = DefaultCheckTTL
	}
	cp := u.cachePath()
	if cp != "" {
		if st, err := os.Stat(cp); err == nil && u.now().Sub(st.ModTime()) < ttl {
			if raw, rErr := os.ReadFile(cp); rErr == nil {
				var cached ReleaseInfo
				if jErr := json.Unmarshal(raw, &cached); jErr == nil && cached.LatestVersion != "" {
					curVer := strings.TrimPrefix(strings.TrimSpace(u.CurrentVersion), "v")
					cached.CurrentVersion = curVer
					cached.UpdateAvailable = IsNewer(curVer, cached.LatestVersion)
					return &cached, nil
				}
			}
		}
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return u.CheckLatest(qCtx, "")
}

func (u *Updater) writeCache(info *ReleaseInfo) {
	cp := u.cachePath()
	if cp == "" || info == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cp), 0o700); err != nil {
		return
	}
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(cp, raw, 0o600)
}

func matchReleaseAssets(assets []githubAsset, goos, goarch string) (assetName, assetURL, checksumsURL string) {
	archAliases := []string{strings.ToLower(goarch)}
	if strings.ToLower(goarch) == "amd64" {
		archAliases = append(archAliases, "x86_64")
	}
	if strings.ToLower(goarch) == "arm64" {
		archAliases = append(archAliases, "aarch64")
	}
	osLower := strings.ToLower(goos)

	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if strings.Contains(lower, "checksum") && strings.HasSuffix(lower, ".txt") {
			checksumsURL = a.BrowserDownloadURL
			continue
		}
		if !strings.Contains(lower, osLower) {
			continue
		}
		archMatch := false
		for _, alias := range archAliases {
			if strings.Contains(lower, alias) {
				archMatch = true
				break
			}
		}
		if !archMatch {
			continue
		}
		if osLower == "windows" && strings.HasSuffix(lower, ".zip") {
			assetName = a.Name
			assetURL = a.BrowserDownloadURL
		} else if osLower != "windows" && (strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".zip")) {
			if assetURL == "" || strings.HasSuffix(lower, ".tar.gz") {
				assetName = a.Name
				assetURL = a.BrowserDownloadURL
			}
		}
	}
	return assetName, assetURL, checksumsURL
}

// SelfUpdate downloads, verifies SHA-256, extracts, and atomically installs the latest (or specified) release binary.
func (u *Updater) SelfUpdate(ctx context.Context, tag string) (*UpdateResult, error) {
	info, err := u.CheckLatest(ctx, tag)
	if err != nil {
		return nil, err
	}
	if !info.UpdateAvailable && strings.TrimSpace(tag) == "" {
		return &UpdateResult{
			Info:    *info,
			Updated: false,
			Message: fmt.Sprintf("bizagent is already up to date (v%s).", info.CurrentVersion),
		}, nil
	}
	if info.AssetURL == "" {
		return nil, fmt.Errorf("no release archive found for %s/%s in %s", u.GOOS, u.GOARCH, info.TagName)
	}

	archiveBytes, err := u.downloadBytes(ctx, info.AssetURL, 64*1024*1024)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", info.AssetName, err)
	}

	checksumVerified := false
	if info.ChecksumsURL != "" {
		csBytes, csErr := u.downloadBytes(ctx, info.ChecksumsURL, 1*1024*1024)
		if csErr != nil {
			return nil, fmt.Errorf("download checksums.txt: %w", csErr)
		}
		if err := verifySHA256(archiveBytes, info.AssetName, string(csBytes)); err != nil {
			return nil, err
		}
		checksumVerified = true
	}

	wantBin := "bizagent"
	if strings.ToLower(u.GOOS) == "windows" {
		wantBin = "bizagent.exe"
	}
	binBytes, err := extractBinaryFromArchive(info.AssetName, archiveBytes, wantBin)
	if err != nil {
		return nil, fmt.Errorf("extract %s from %s: %w", wantBin, info.AssetName, err)
	}

	targetPath := strings.TrimSpace(u.TargetExePath)
	if targetPath == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return nil, fmt.Errorf("locate current executable: %w", exeErr)
		}
		targetPath = exe
	}
	if err := ApplyBinaryUpdate(targetPath, binBytes); err != nil {
		return nil, fmt.Errorf("replace binary %s: %w", targetPath, err)
	}

	wrapperUpdated := updateDaemonWrapperVersion(u.HomeDir, info.LatestVersion)

	return &UpdateResult{
		Info:               *info,
		Updated:            true,
		ChecksumVerified:   checksumVerified,
		BinaryPath:         targetPath,
		DaemonWrapperFixed: wrapperUpdated,
		Message:            fmt.Sprintf("Updated bizagent v%s -> v%s (%s).", info.CurrentVersion, info.LatestVersion, targetPath),
	}, nil
}

func (u *Updater) downloadBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "bizagent-updater/"+u.CurrentVersion)
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, rawURL)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func verifySHA256(data []byte, assetName, checksumsText string) error {
	expected := ""
	for _, line := range strings.Split(checksumsText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		fname := strings.TrimPrefix(fields[1], "*")
		if strings.EqualFold(filepath.Base(fname), filepath.Base(assetName)) {
			expected = strings.ToLower(fields[0])
			break
		}
	}
	if expected == "" {
		return fmt.Errorf("asset %q not listed in checksums.txt", assetName)
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if actual != expected {
		return fmt.Errorf("SHA-256 checksum mismatch for %s: expected %s, got %s", assetName, expected, actual)
	}
	return nil
}

func extractBinaryFromArchive(archiveName string, archiveBytes []byte, wantBinary string) ([]byte, error) {
	lower := strings.ToLower(archiveName)
	if strings.HasSuffix(lower, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if strings.EqualFold(path.Base(strings.ReplaceAll(f.Name, "\\", "/")), wantBinary) {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 64*1024*1024))
			}
		}
		return nil, fmt.Errorf("%s not found in zip archive", wantBinary)
	}

	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		gz, err := gzip.NewReader(bytes.NewReader(archiveBytes))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			if strings.EqualFold(path.Base(hdr.Name), wantBinary) {
				return io.ReadAll(io.LimitReader(tr, 64*1024*1024))
			}
		}
		return nil, fmt.Errorf("%s not found in tar.gz archive", wantBinary)
	}

	return nil, fmt.Errorf("unsupported archive format: %s", archiveName)
}

// ApplyBinaryUpdate atomically replaces targetExePath using a Windows-safe .old backup swap.
func ApplyBinaryUpdate(targetExePath string, newBinary []byte) error {
	if len(newBinary) == 0 {
		return fmt.Errorf("new binary payload is empty")
	}
	dir := filepath.Dir(targetExePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	newPath := targetExePath + ".new"
	oldPath := targetExePath + ".old"
	_ = os.Remove(newPath)
	_ = os.Remove(oldPath)

	if err := os.WriteFile(newPath, newBinary, 0o755); err != nil {
		return err
	}

	// If target does not exist yet, simply rename .new -> target.
	if _, err := os.Stat(targetExePath); os.IsNotExist(err) {
		return os.Rename(newPath, targetExePath)
	}

	// On Windows (or whenever target is locked), move running target -> .old before moving .new -> target.
	if err := os.Rename(targetExePath, oldPath); err != nil {
		_ = os.Remove(newPath)
		return err
	}
	if err := os.Rename(newPath, targetExePath); err != nil {
		// Roll back original binary.
		_ = os.Rename(oldPath, targetExePath)
		_ = os.Remove(newPath)
		return err
	}
	// Best-effort cleanup of .old (ignored if locked on Windows; cleaned up on next startup).
	_ = os.Remove(oldPath)
	return nil
}

var daemonVersionPinRe = regexp.MustCompile(`bizagent-daemon(==|>=)[0-9A-Za-z._-]+`)

func updateDaemonWrapperVersion(homeDir, latestVersion string) bool {
	if strings.TrimSpace(homeDir) == "" || strings.TrimSpace(latestVersion) == "" {
		return false
	}
	updated := false
	for _, name := range []string{"bizagent-daemon.cmd", "bizagent-daemon"} {
		p := filepath.Join(homeDir, "bin", name)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		content := string(raw)
		if !daemonVersionPinRe.MatchString(content) {
			continue
		}
		replaced := daemonVersionPinRe.ReplaceAllString(content, "bizagent-daemon>="+latestVersion)
		if replaced != content {
			if wErr := os.WriteFile(p, []byte(replaced), 0o755); wErr == nil {
				updated = true
			}
		}
	}
	return updated
}
