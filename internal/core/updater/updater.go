// Package updater implements pure-Go GitHub Releases update checking,
// SHA-256 verified update staging, crash/power-loss recovery, and safe in-place
// replacement script generation. Zero GUI/Wails dependencies (Spec Section 0/2/12).
package updater

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sysinfo"
)

const (
	DefaultRepoOwner       = "asny374"
	DefaultRepoName        = "OmniForge"
	DefaultWebBaseURL      = "https://github.com"
	DefaultAPIBaseURL      = "https://api.github.com"
	DefaultReleasesPageURL = "https://github.com/asny374/OmniForge/releases"

	DefaultCheckTimeout    = 15 * time.Second
	DefaultDownloadTimeout = 15 * time.Minute

	MaxChecksumBytes       = 1 << 20   // 1 MiB
	MaxDownloadBytes       = 512 << 20 // 512 MiB
	MaxExtractedFileBytes  = 256 << 20 // 256 MiB
	MaxExtractedTotalBytes = 512 << 20 // 512 MiB
)

// SemVer represents a parsed Semantic Version 2.0.0 string.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
	Raw        string
}

var (
	semverRe   = regexp.MustCompile(`^[vV]?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)
	htmlTagRe  = regexp.MustCompile(`<[^>]+>`)
	blankLines = regexp.MustCompile(`\n{3,}`)
)

// ParseVersion parses a semver string with optional leading 'v'.
func ParseVersion(raw string) (SemVer, error) {
	trimmed := strings.TrimSpace(raw)
	m := semverRe.FindStringSubmatch(trimmed)
	if m == nil {
		return SemVer{}, fmt.Errorf("invalid semver %q", raw)
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return SemVer{}, err
	}
	minor, err := strconv.Atoi(m[2])
	if err != nil {
		return SemVer{}, err
	}
	patch, err := strconv.Atoi(m[3])
	if err != nil {
		return SemVer{}, err
	}
	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: m[4],
		Build:      m[5],
		Raw:        strings.TrimPrefix(strings.TrimPrefix(trimmed, "v"), "V"),
	}, nil
}

// IsDevVersion reports whether raw represents an untagged local development build (0.0.0-dev...).
func IsDevVersion(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(trimmed, "v"), "V"))
	return norm == "0.0.0" || norm == "0.0.0-dev" || strings.HasPrefix(norm, "0.0.0-dev+") || strings.HasPrefix(norm, "0.0.0-dev.")
}

// CompareVersions compares two semver strings per SemVer 2.0.0 precedence rules.
// Returns -1 if a < b, 0 if a == b, +1 if a > b. Build metadata (+...) is ignored.
func CompareVersions(a, b string) (int, error) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, err
	}
	if va.Major != vb.Major {
		return cmpInt(va.Major, vb.Major), nil
	}
	if va.Minor != vb.Minor {
		return cmpInt(va.Minor, vb.Minor), nil
	}
	if va.Patch != vb.Patch {
		return cmpInt(va.Patch, vb.Patch), nil
	}
	if va.Prerelease == vb.Prerelease {
		return 0, nil
	}
	if va.Prerelease == "" {
		return 1, nil
	}
	if vb.Prerelease == "" {
		return -1, nil
	}
	pa := strings.Split(va.Prerelease, ".")
	pb := strings.Split(vb.Prerelease, ".")
	minLen := len(pa)
	if len(pb) < minLen {
		minLen = len(pb)
	}
	for i := 0; i < minLen; i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		switch {
		case errA == nil && errB == nil:
			return cmpInt(na, nb), nil
		case errA == nil && errB != nil:
			return -1, nil
		case errA != nil && errB == nil:
			return 1, nil
		default:
			if pa[i] < pb[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	return cmpInt(len(pa), len(pb)), nil
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// ValidateExternalURL ensures a URL intended to be opened in the user's browser is a safe HTTPS link.
func ValidateExternalURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "目标链接不能为空。", "empty url")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", apperr.New(apperr.CodeInvalidPath, "链接包含非法控制字符。", trimmed)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "链接格式无效。", trimmed)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", apperr.New(apperr.CodeBlocked, "出于安全限制，仅允许打开 https:// 外部链接。", trimmed)
	}
	return u.String(), nil
}

func validateDownloadURL(rawURL string, allowHTTP bool) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "更新下载地址不能为空。", "empty download url")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "更新下载地址格式无效。", trimmed)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowHTTP && scheme == "http") {
		return "", apperr.New(apperr.CodeBlocked, "出于安全限制，更新包仅允许通过 HTTPS 下载。", trimmed)
	}
	return u.String(), nil
}

// CheckOptions configures a GitHub Releases latest version check.
type CheckOptions struct {
	CurrentVersion string
	Owner          string
	Repo           string
	WebBaseURL     string // Preferred non-API host (default https://github.com)
	APIBaseURL     string // Fallback REST API host (default https://api.github.com)
	HTTPClient     *http.Client
	ForceCheckDev  bool // When false (default), 0.0.0-dev builds skip update checking cleanly
}

// CheckResult summarizes the outcome of checking GitHub Releases for updates.
type CheckResult struct {
	CurrentVersion   string `json:"currentVersion"`
	LatestVersion    string `json:"latestVersion"`
	LatestTag        string `json:"latestTag"`
	UpdateAvailable  bool   `json:"updateAvailable"`
	IsDevBuild       bool   `json:"isDevBuild"`
	Skipped          bool   `json:"skipped,omitempty"`
	CheckSource      string `json:"checkSource,omitempty"` // "web_redirect" | "github_api" | "skipped_dev"
	ReleaseName      string `json:"releaseName"`
	ReleaseNotes     string `json:"releaseNotes"`
	PublishedAt      string `json:"publishedAt"`
	ReleaseURL       string `json:"releaseUrl"`
	AssetName        string `json:"assetName,omitempty"`
	AssetDownloadURL string `json:"assetDownloadUrl,omitempty"`
	AssetSizeBytes   int64  `json:"assetSizeBytes,omitempty"`
	ChecksumsURL     string `json:"checksumsUrl,omitempty"`
	CheckedAt        string `json:"checkedAt"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubReleaseResponse struct {
	TagName     string               `json:"tag_name"`
	Name        string               `json:"name"`
	Body        string               `json:"body"`
	HTMLURL     string               `json:"html_url"`
	PublishedAt string               `json:"published_at"`
	Draft       bool                 `json:"draft"`
	Prerelease  bool                 `json:"prerelease"`
	Assets      []githubReleaseAsset `json:"assets"`
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title   string `xml:"title"`
	Updated string `xml:"updated"`
	Content string `xml:"content"`
	Link    struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

// CheckLatest checks the latest published OmniForge release.
// Dev builds (0.0.0-dev+...) skip network checks unless ForceCheckDev is true.
// For release builds, it prefers GitHub's non-API releases/latest redirect + releases.atom feed
// (avoiding the 60 req/hr unauthenticated GitHub API rate limit) and falls back to the REST API.
func CheckLatest(ctx context.Context, opts CheckOptions) (CheckResult, error) {
	owner := strings.TrimSpace(opts.Owner)
	if owner == "" {
		owner = DefaultRepoOwner
	}
	repo := strings.TrimSpace(opts.Repo)
	if repo == "" {
		repo = DefaultRepoName
	}

	curVer := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(opts.CurrentVersion), "v"), "V")
	if curVer == "" {
		curVer = "0.0.0-dev"
	}
	isDev := IsDevVersion(curVer)
	if isDev && !opts.ForceCheckDev {
		return CheckResult{
			CurrentVersion: curVer,
			IsDevBuild:     true,
			Skipped:        true,
			CheckSource:    "skipped_dev",
			ReleaseURL:     fmt.Sprintf("https://github.com/%s/%s/releases", owner, repo),
			CheckedAt:      time.Now().Format("2006-01-02 15:04:05"),
		}, nil
	}

	client := opts.HTTPClient
	if client == nil {
		client = defaultHTTPClient(DefaultCheckTimeout)
	}

	// If caller explicitly passed a custom APIBaseURL without WebBaseURL (e.g. REST API mock test),
	// use REST API directly; otherwise prefer zero-quota web redirect + Atom feed first.
	explicitAPIOnly := strings.TrimSpace(opts.APIBaseURL) != "" && strings.TrimSpace(opts.WebBaseURL) == ""
	var webErr error
	if !explicitAPIOnly {
		webBase := strings.TrimRight(strings.TrimSpace(opts.WebBaseURL), "/")
		if webBase == "" {
			webBase = DefaultWebBaseURL
		}
		if res, err := checkViaWebRedirectAndAtom(ctx, client, webBase, owner, repo, curVer, isDev); err == nil {
			return res, nil
		} else {
			webErr = err
			if errors.Is(ctx.Err(), context.Canceled) {
				return CheckResult{}, apperr.New(apperr.CodeTaskCancelled, "已取消检查更新。", "")
			}
		}
	}

	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	res, apiErr := checkViaGitHubAPI(ctx, client, apiBase, owner, repo, curVer, isDev)
	if apiErr != nil {
		// If web error was a clearer network/timeout diagnosis and API failed similarly, return API's classified error.
		_ = webErr
		return CheckResult{}, apiErr
	}
	return res, nil
}

func checkViaWebRedirectAndAtom(
	ctx context.Context,
	baseClient *http.Client,
	webBase, owner, repo, curVer string,
	isDev bool,
) (CheckResult, error) {
	noRedirectClient := *baseClient
	noRedirectClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}

	latestURL := fmt.Sprintf("%s/%s/%s/releases/latest", webBase, url.PathEscape(owner), url.PathEscape(repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return CheckResult{}, err
	}
	req.Header.Set("User-Agent", userAgent(curVer))

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return CheckResult{}, classifyNetworkError(err, latestURL, "检查更新")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden {
		return CheckResult{}, apperr.New(apperr.CodeToolTimeout, "GitHub 访问频率受限（限流），请稍后再试或点击下方按钮前往 Release 页面查看。", latestURL)
	}
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusPermanentRedirect {
		return CheckResult{}, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, latestURL)
	}

	loc := strings.TrimSpace(resp.Header.Get("Location"))
	tag := extractTagFromReleaseLocation(loc)
	if tag == "" {
		return CheckResult{}, fmt.Errorf("could not parse tag from Location %q", loc)
	}
	latestSV, err := ParseVersion(tag)
	if err != nil {
		return CheckResult{}, err
	}

	releaseURL := loc
	if strings.HasPrefix(releaseURL, "/") {
		releaseURL = webBase + releaseURL
	}
	if releaseURL == "" {
		releaseURL = fmt.Sprintf("%s/%s/%s/releases/tag/%s", webBase, owner, repo, tag)
	}

	releaseName := "OmniForge " + tag
	publishedAt := ""
	releaseNotes := ""

	// Best-effort Atom feed fetch (also zero API rate limit) for release notes & published timestamp.
	atomURL := fmt.Sprintf("%s/%s/%s/releases.atom", webBase, url.PathEscape(owner), url.PathEscape(repo))
	if entry, ok := fetchAtomEntryForTag(ctx, baseClient, atomURL, curVer, tag); ok {
		if strings.TrimSpace(entry.Title) != "" {
			releaseName = strings.TrimSpace(entry.Title)
		}
		publishedAt = strings.TrimSpace(entry.Updated)
		releaseNotes = stripAtomHTML(entry.Content)
	}

	// Probe standard release assets (OmniForge-v<ver>-win-x64.zip & SHA256SUMS.txt) via HEAD.
	assetName := fmt.Sprintf("OmniForge-v%s-win-x64.zip", latestSV.Raw)
	dlBase := fmt.Sprintf("%s/%s/%s/releases/download/%s", webBase, url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(tag))
	assetURL := dlBase + "/" + assetName
	checksumsURL := dlBase + "/SHA256SUMS.txt"

	assetSize, assetOK := probeAssetHead(ctx, baseClient, assetURL, curVer)
	if !assetOK {
		// Fall back to REST API if asset name doesn't match the standard template.
		return CheckResult{}, fmt.Errorf("standard asset %s not confirmed via HEAD", assetName)
	}
	if _, sumOK := probeAssetHead(ctx, baseClient, checksumsURL, curVer); !sumOK {
		checksumsURL = ""
	}

	updateAvailable := false
	if !isDev {
		if cmp, cmpErr := CompareVersions(curVer, latestSV.Raw); cmpErr == nil && cmp < 0 {
			updateAvailable = true
		}
	}

	return CheckResult{
		CurrentVersion:   curVer,
		LatestVersion:    latestSV.Raw,
		LatestTag:        tag,
		UpdateAvailable:  updateAvailable,
		IsDevBuild:       isDev,
		CheckSource:      "web_redirect",
		ReleaseName:      releaseName,
		ReleaseNotes:     releaseNotes,
		PublishedAt:      publishedAt,
		ReleaseURL:       releaseURL,
		AssetName:        assetName,
		AssetDownloadURL: assetURL,
		AssetSizeBytes:   assetSize,
		ChecksumsURL:     checksumsURL,
		CheckedAt:        time.Now().Format("2006-01-02 15:04:05"),
	}, nil
}

func extractTagFromReleaseLocation(loc string) string {
	trimmed := strings.TrimSpace(loc)
	idx := strings.LastIndex(trimmed, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	tag := trimmed[idx+len("/releases/tag/"):]
	if q := strings.IndexAny(tag, "?#"); q >= 0 {
		tag = tag[:q]
	}
	tag = strings.Trim(tag, "/")
	if unesc, err := url.PathUnescape(tag); err == nil {
		tag = unesc
	}
	return strings.TrimSpace(tag)
}

func fetchAtomEntryForTag(ctx context.Context, client *http.Client, atomURL, curVer, tag string) (atomEntry, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, atomURL, nil)
	if err != nil {
		return atomEntry{}, false
	}
	req.Header.Set("User-Agent", userAgent(curVer))
	req.Header.Set("Accept", "application/atom+xml, application/xml, text/xml")
	resp, err := client.Do(req)
	if err != nil {
		return atomEntry{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return atomEntry{}, false
	}
	var feed atomFeed
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&feed); err != nil {
		return atomEntry{}, false
	}
	suffix := "/releases/tag/" + strings.ToLower(tag)
	for _, e := range feed.Entries {
		if strings.HasSuffix(strings.ToLower(strings.TrimRight(e.Link.Href, "/")), suffix) ||
			strings.Contains(strings.ToLower(e.Title), strings.ToLower(tag)) {
			return e, true
		}
	}
	return atomEntry{}, false
}

func stripAtomHTML(raw string) string {
	s := strings.ReplaceAll(raw, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "</li>", "\n")
	s = strings.ReplaceAll(s, "</p>", "\n")
	s = strings.ReplaceAll(s, "</h3>", "\n")
	s = strings.ReplaceAll(s, "</h2>", "\n")
	s = strings.ReplaceAll(s, "<li>", "- ")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t != "" {
			out = append(out, t)
		}
	}
	return blankLines.ReplaceAllString(strings.Join(out, "\n"), "\n\n")
}

func probeAssetHead(ctx context.Context, client *http.Client, rawURL, curVer string) (int64, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("User-Agent", userAgent(curVer))
	resp, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.ContentLength, true
	}
	return 0, false
}

func checkViaGitHubAPI(
	ctx context.Context,
	client *http.Client,
	baseURL, owner, repo, curVer string,
	isDev bool,
) (CheckResult, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/latest", baseURL, url.PathEscape(owner), url.PathEscape(repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return CheckResult{}, apperr.Wrap(apperr.CodeInternalError, "构造更新检查请求失败。", endpoint, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent(curVer))

	resp, err := client.Do(req)
	if err != nil {
		return CheckResult{}, classifyNetworkError(err, endpoint, "检查更新")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return CheckResult{}, apperr.New(apperr.CodeFileNotFound, "暂未在 GitHub Releases 找到已发布的正式版本。", fmt.Sprintf("status=404 url=%s", endpoint))
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return CheckResult{}, apperr.New(apperr.CodeToolTimeout, "GitHub API 访问频率受限（限流），请稍后再试或点击下方按钮前往 Release 页面手动下载。", fmt.Sprintf("status=%d url=%s", resp.StatusCode, endpoint))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CheckResult{}, apperr.New(apperr.CodeToolNonZeroExit, fmt.Sprintf("GitHub 更新服务返回异常状态码 (%d)，请稍后重试或前往 Release 页面手动下载。", resp.StatusCode), fmt.Sprintf("status=%d url=%s", resp.StatusCode, endpoint))
	}

	var rel githubReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return CheckResult{}, apperr.Wrap(apperr.CodeToolOutputBroken, "解析 GitHub Release 响应数据失败。", endpoint, err)
	}

	latestTag := strings.TrimSpace(rel.TagName)
	if latestTag == "" {
		return CheckResult{}, apperr.New(apperr.CodeToolOutputBroken, "GitHub Release 未包含有效的版本标签。", endpoint)
	}
	latestSV, err := ParseVersion(latestTag)
	if err != nil {
		return CheckResult{}, apperr.Wrap(apperr.CodeToolOutputBroken, fmt.Sprintf("最新版本标签 %q 不是有效的语义化版本号。", latestTag), endpoint, err)
	}

	updateAvailable := false
	if !isDev {
		if cmp, cmpErr := CompareVersions(curVer, latestSV.Raw); cmpErr == nil && cmp < 0 {
			updateAvailable = true
		}
	}

	pkgAsset, checksumsURL := selectReleaseAssets(rel.Assets)
	releaseURL := strings.TrimSpace(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = fmt.Sprintf("https://github.com/%s/%s/releases/tag/%s", owner, repo, latestTag)
	}
	releaseName := strings.TrimSpace(rel.Name)
	if releaseName == "" {
		releaseName = "OmniForge " + latestTag
	}

	res := CheckResult{
		CurrentVersion:  curVer,
		LatestVersion:   latestSV.Raw,
		LatestTag:       latestTag,
		UpdateAvailable: updateAvailable,
		IsDevBuild:      isDev,
		CheckSource:     "github_api",
		ReleaseName:     releaseName,
		ReleaseNotes:    strings.TrimSpace(rel.Body),
		PublishedAt:     strings.TrimSpace(rel.PublishedAt),
		ReleaseURL:      releaseURL,
		ChecksumsURL:    checksumsURL,
		CheckedAt:       time.Now().Format("2006-01-02 15:04:05"),
	}
	if pkgAsset != nil {
		res.AssetName = pkgAsset.Name
		res.AssetDownloadURL = pkgAsset.BrowserDownloadURL
		res.AssetSizeBytes = pkgAsset.Size
	}
	return res, nil
}

func classifyNetworkError(err error, endpoint, action string) *apperr.Error {
	if errors.Is(err, context.Canceled) {
		return apperr.New(apperr.CodeTaskCancelled, fmt.Sprintf("已取消%s。", action), endpoint)
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return apperr.Wrap(
			apperr.CodeToolTimeout,
			fmt.Sprintf("%s超时（连接 GitHub 无响应），请检查网络或系统代理后重试，也可点击下方按钮前往 Release 页面手动下载。", action),
			endpoint,
			err,
		)
	}
	return apperr.Wrap(
		apperr.CodeToolNonZeroExit,
		fmt.Sprintf("网络不通，无法连接 GitHub 完成%s，请检查网络连接或系统代理设置后重试，也可前往 Release 页面手动下载。", action),
		endpoint,
		err,
	)
}

func selectReleaseAssets(assets []githubReleaseAsset) (*githubReleaseAsset, string) {
	var bestPkg *githubReleaseAsset
	var fallbackZip *githubReleaseAsset
	var checksumsURL string

	for i := range assets {
		a := &assets[i]
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		if lower == "sha256sums.txt" {
			checksumsURL = strings.TrimSpace(a.BrowserDownloadURL)
			continue
		}
		if strings.HasSuffix(lower, ".zip") {
			if strings.Contains(lower, "win-x64") {
				if bestPkg == nil || strings.HasPrefix(lower, "omniforge-") {
					bestPkg = a
				}
			} else if fallbackZip == nil {
				fallbackZip = a
			}
		}
	}
	if bestPkg == nil {
		bestPkg = fallbackZip
	}
	return bestPkg, checksumsURL
}

// ParseSHA256Sums extracts the expected lowercase 64-hex SHA-256 digest for targetName
// from a standard sha256sum / SHA256SUMS.txt file.
func ParseSHA256Sums(content, targetName string) (string, bool) {
	want := strings.ToLower(filepath.Base(strings.TrimSpace(targetName)))
	if want == "" {
		return "", false
	}
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(hash) != 64 || !isLowerHex(hash) {
			continue
		}
		filePart := strings.TrimSpace(strings.TrimPrefix(line[len(fields[0]):], " "))
		filePart = strings.TrimLeft(filePart, " \t*")
		base := strings.ToLower(path.Base(strings.ReplaceAll(filePart, "\\", "/")))
		if base == want {
			return hash, true
		}
	}
	return "", false
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// DownloadRequest identifies the release asset and checksums file to download and stage.
type DownloadRequest struct {
	Version          string `json:"version"`
	Tag              string `json:"tag"`
	AssetName        string `json:"assetName"`
	AssetDownloadURL string `json:"assetDownloadUrl"`
	ChecksumsURL     string `json:"checksumsUrl"`
	ExpectedSize     int64  `json:"expectedSize,omitempty"`
}

// DownloadOptions controls where and how an update package is downloaded and staged.
type DownloadOptions struct {
	InstallDir     string
	DataRoot       string
	StagingRoot    string
	CurrentVersion string
	HTTPClient     *http.Client
	AllowHTTP      bool // Only for local unit tests using httptest.Server
}

// DownloadProgress reports streaming download/verification progress.
type DownloadProgress struct {
	Percent         float64
	StageText       string
	DownloadedBytes int64
	TotalBytes      int64
}

// StagedUpdate represents a SHA-256 verified and safely extracted update ready for in-place apply.
type StagedUpdate struct {
	Version        string   `json:"version"`
	Tag            string   `json:"tag"`
	StagingDir     string   `json:"stagingDir"`
	ZipPath        string   `json:"zipPath"`
	ExtractDir     string   `json:"extractDir"`
	ExpectedSHA256 string   `json:"expectedSha256"`
	ActualSHA256   string   `json:"actualSha256"`
	ChecksumSource string   `json:"checksumSource"`
	FileCount      int      `json:"fileCount"`
	PluginFiles    []string `json:"pluginFiles"`
	DownloadedAt   string   `json:"downloadedAt"`
}

// DownloadAndStage probes target writability & disk space FIRST, then downloads the archive and
// SHA256SUMS.txt, verifies SHA-256 integrity, records update_state.json phases, and safely extracts
// ONLY OmniForge.exe and plugins/ into StagingRoot without touching OmniForge_Data.
func DownloadAndStage(ctx context.Context, req DownloadRequest, opts DownloadOptions, onProgress func(DownloadProgress)) (*StagedUpdate, error) {
	report := func(pct float64, text string, done, total int64) {
		if onProgress != nil {
			onProgress(DownloadProgress{
				Percent:         pct,
				StageText:       text,
				DownloadedBytes: done,
				TotalBytes:      total,
			})
		}
	}

	assetName := strings.TrimSpace(req.AssetName)
	if assetName == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "当前 Release 未提供可下载的 Windows 压缩包。", "empty assetName")
	}
	assetURL, err := validateDownloadURL(req.AssetDownloadURL, opts.AllowHTTP)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.ChecksumsURL) == "" {
		return nil, apperr.New(apperr.CodeBlocked, "该版本缺少 SHA256SUMS.txt 校验文件，为确保安全暂不支持一键安装，请前往 GitHub Release 页面手动核对下载。", "missing checksumsUrl")
	}
	checksumsURL, err := validateDownloadURL(req.ChecksumsURL, opts.AllowHTTP)
	if err != nil {
		return nil, err
	}

	stagingRoot := sysinfo.ExpandLongPath(strings.TrimSpace(opts.StagingRoot))
	if stagingRoot == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "更新暂存目录路径无效。", "empty stagingRoot")
	}

	// Precheck write permission & 3x disk space BEFORE downloading anything.
	report(2, "正在检查安装目录写权限与磁盘剩余空间...", 0, req.ExpectedSize)
	if err := PrecheckInstallTarget(opts.InstallDir, stagingRoot, req.ExpectedSize); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(stagingRoot, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建更新暂存目录。", stagingRoot, err)
	}

	// Clean previous staging contents so stale partial files never remain.
	zipPath := filepath.Join(stagingRoot, "package.zip")
	extractDir := filepath.Join(stagingRoot, "extracted")
	backupDir := filepath.Join(stagingRoot, "backup")
	statePath := StateFilePath(stagingRoot)
	_ = os.Remove(zipPath)
	_ = os.RemoveAll(extractDir)
	_ = os.RemoveAll(backupDir)

	client := opts.HTTPClient
	if client == nil {
		client = defaultHTTPClient(DefaultDownloadTimeout)
	}

	report(5, "正在获取 SHA256SUMS.txt 校验清单...", 0, req.ExpectedSize)
	sumsContent, err := fetchSmallText(ctx, client, checksumsURL, opts.CurrentVersion, MaxChecksumBytes)
	if err != nil {
		return nil, err
	}
	expectedHash, found := ParseSHA256Sums(sumsContent, assetName)
	if !found {
		return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("SHA256SUMS.txt 中未找到 %s 对应的校验值，已中止下载。", assetName), checksumsURL)
	}

	report(10, fmt.Sprintf("正在下载 %s ...", assetName), 0, req.ExpectedSize)
	actualHash, err := downloadFileWithSHA256(ctx, client, assetURL, opts.CurrentVersion, zipPath, req.ExpectedSize, func(done, total int64) {
		pct := 10.0
		if total > 0 {
			ratio := float64(done) / float64(total)
			if ratio > 1 {
				ratio = 1
			}
			pct = 10.0 + ratio*70.0
		}
		report(pct, fmt.Sprintf("正在下载 %s (%s / %s)...", assetName, formatMiB(done), formatMiB(total)), done, total)
	})
	if err != nil {
		_ = os.Remove(zipPath)
		return nil, err
	}

	ver := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(req.Version), "v"), "V")
	tag := strings.TrimSpace(req.Tag)
	if tag == "" && ver != "" {
		tag = "v" + ver
	}
	_ = WriteUpdateState(statePath, UpdateState{
		Phase:         PhaseDownloaded,
		FromVersion:   opts.CurrentVersion,
		TargetVersion: ver,
		TargetTag:     tag,
		InstallDir:    opts.InstallDir,
		DataRoot:      opts.DataRoot,
		StagingDir:    stagingRoot,
	})

	report(82, "正在比对 SHA-256 完整性校验值...", req.ExpectedSize, req.ExpectedSize)
	if !strings.EqualFold(actualHash, expectedHash) {
		_ = os.Remove(zipPath)
		return nil, apperr.New(
			apperr.CodeCorruptedInput,
			"下载的更新包 SHA-256 校验不匹配，可能已损坏或被篡改，已自动清理并保持旧版可用。",
			fmt.Sprintf("expected=%s actual=%s", expectedHash, actualHash),
		)
	}

	report(88, "SHA-256 校验通过，正在安全解包并检查目录结构...", req.ExpectedSize, req.ExpectedSize)
	fileCount, plugins, err := extractUpdateZipSafely(zipPath, extractDir)
	if err != nil {
		_ = os.RemoveAll(extractDir)
		return nil, err
	}

	_ = WriteUpdateState(statePath, UpdateState{
		Phase:         PhaseVerified,
		FromVersion:   opts.CurrentVersion,
		TargetVersion: ver,
		TargetTag:     tag,
		InstallDir:    opts.InstallDir,
		DataRoot:      opts.DataRoot,
		StagingDir:    stagingRoot,
	})

	report(100, "更新包已校验并就绪，等待确认安装", req.ExpectedSize, req.ExpectedSize)
	return &StagedUpdate{
		Version:        ver,
		Tag:            tag,
		StagingDir:     stagingRoot,
		ZipPath:        zipPath,
		ExtractDir:     extractDir,
		ExpectedSHA256: expectedHash,
		ActualSHA256:   actualHash,
		ChecksumSource: "SHA256SUMS.txt",
		FileCount:      fileCount,
		PluginFiles:    plugins,
		DownloadedAt:   time.Now().Format("2006-01-02 15:04:05"),
	}, nil
}

func fetchSmallText(ctx context.Context, client *http.Client, rawURL, curVer string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInternalError, "构造校验文件下载请求失败。", rawURL, err)
	}
	req.Header.Set("User-Agent", userAgent(curVer))
	resp, err := client.Do(req)
	if err != nil {
		return "", classifyNetworkError(err, rawURL, "下载 SHA256SUMS.txt")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return "", apperr.New(apperr.CodeToolTimeout, "GitHub 下载频率受限（限流），请稍后再试或前往 Release 页面手动下载。", rawURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", apperr.New(apperr.CodeToolNonZeroExit, fmt.Sprintf("下载 SHA256SUMS.txt 返回异常状态码 (%d)。", resp.StatusCode), rawURL)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeCorruptedInput, "读取 SHA256SUMS.txt 失败。", rawURL, err)
	}
	if int64(len(raw)) > maxBytes {
		return "", apperr.New(apperr.CodeCorruptedInput, "SHA256SUMS.txt 文件异常过大，已中止。", rawURL)
	}
	return string(raw), nil
}

func downloadFileWithSHA256(
	ctx context.Context,
	client *http.Client,
	rawURL, curVer, destPath string,
	expectedSize int64,
	onChunk func(done, total int64),
) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInternalError, "构造更新包下载请求失败。", rawURL, err)
	}
	req.Header.Set("User-Agent", userAgent(curVer))
	resp, err := client.Do(req)
	if err != nil {
		return "", classifyNetworkError(err, rawURL, "下载更新包")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return "", apperr.New(apperr.CodeToolTimeout, "GitHub 下载频率受限（限流），请稍后再试或前往 Release 页面手动下载。", rawURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", apperr.New(apperr.CodeToolNonZeroExit, fmt.Sprintf("下载更新包返回异常状态码 (%d)。", resp.StatusCode), rawURL)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}
	if total > MaxDownloadBytes {
		return "", apperr.New(apperr.CodeCorruptedInput, "更新包体积超出安全上限，已中止下载。", fmt.Sprintf("size=%d", total))
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入暂存更新包文件。", destPath, err)
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var written int64
	lastEmit := time.Now()

	for {
		if err := ctx.Err(); err != nil {
			return "", apperr.New(apperr.CodeTaskCancelled, "已取消下载更新包。", "")
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > MaxDownloadBytes {
				return "", apperr.New(apperr.CodeCorruptedInput, "更新包下载流超出安全上限，已中止。", fmt.Sprintf("written=%d", written))
			}
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				return "", apperr.Wrap(apperr.CodeStateSaveFailed, "写入更新包数据时出错（请检查磁盘空间）。", destPath, wErr)
			}
			_, _ = hasher.Write(buf[:n])
			if onChunk != nil && time.Since(lastEmit) >= 120*time.Millisecond {
				lastEmit = time.Now()
				onChunk(written, total)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", apperr.New(apperr.CodeTaskCancelled, "已取消下载更新包。", "")
			}
			return "", classifyNetworkError(readErr, rawURL, "下载更新包")
		}
	}
	if onChunk != nil {
		onChunk(written, total)
	}
	if err := f.Sync(); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "刷新更新包磁盘缓存失败。", destPath, err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// extractUpdateZipSafely unpacks ONLY OmniForge.exe and plugins/* into extractDir.
// Any entry attempting path traversal, symlinks, or touching OmniForge_Data/ is rejected.
func extractUpdateZipSafely(zipPath, extractDir string) (int, []string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开更新压缩包，文件可能已损坏。", zipPath, err)
	}
	defer zr.Close()

	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return 0, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建更新解包目录。", extractDir, err)
	}

	var (
		totalExtracted int64
		fileCount      int
		hasMainExe     bool
		plugins        []string
		seenEntries    = make(map[string]bool, len(zr.File))
	)

	for _, zf := range zr.File {
		norm := strings.ReplaceAll(zf.Name, "\\", "/")
		norm = strings.TrimPrefix(norm, "./")
		if norm == "" || norm == "." {
			continue
		}
		if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新压缩包包含非法绝对路径，已中止安装。", zf.Name)
		}
		cleaned := path.Clean(norm)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新压缩包包含路径穿越条目，已中止安装。", zf.Name)
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新压缩包包含不允许的符号链接，已中止安装。", zf.Name)
		}

		// Normalize duplicate check key per Windows NTFS filename rules (case-insensitive,
		// stripping trailing spaces and dots on every segment) AND reject trailing space/dot names.
		segs := strings.Split(cleaned, "/")
		normSegs := make([]string, len(segs))
		for idx, seg := range segs {
			trimmed := strings.TrimRight(seg, " .")
			if trimmed == "" || trimmed != seg {
				return 0, nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("更新压缩包包含 Windows 非法尾随空格/点号条目：%s。", cleaned), zf.Name)
			}
			normSegs[idx] = strings.ToLower(trimmed)
		}
		dupKey := strings.Join(normSegs, "/")
		if seenEntries[dupKey] {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("更新压缩包存在重复或 Windows 同名冲突条目：%s。", cleaned), zf.Name)
		}
		seenEntries[dupKey] = true
		lower := dupKey
		allowed := lower == "omniforge.exe" || lower == "plugins" || strings.HasPrefix(lower, "plugins/")
		if !allowed {
			return 0, nil, apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("更新压缩包包含非预期文件 %q（为保护用户数据，仅允许更新 OmniForge.exe 与 plugins/）。", cleaned),
				zf.Name,
			)
		}

		targetPath := filepath.Join(extractDir, filepath.FromSlash(cleaned))
		relCheck, relErr := filepath.Rel(extractDir, targetPath)
		if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新压缩包路径校验失败，已中止安装。", zf.Name)
		}

		if zf.FileInfo().IsDir() {
			if err := safepath.MkdirAllInRoot(extractDir, targetPath, 0o755); err != nil {
				return 0, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "创建更新解包目录失败。", targetPath, err)
			}
			continue
		}

		rc, err := zf.Open()
		if err != nil {
			return 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取更新压缩包条目失败。", zf.Name, err)
		}
		out, err := safepath.OpenWriteFileInRoot(extractDir, targetPath, 0o755)
		if err != nil {
			_ = rc.Close()
			return 0, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "安全写出更新文件失败。", targetPath, err)
		}

		n, copyErr := io.Copy(out, io.LimitReader(rc, MaxExtractedFileBytes+1))
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "解压更新文件失败。", zf.Name, copyErr)
		}
		if closeErr != nil {
			return 0, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "关闭更新文件失败。", targetPath, closeErr)
		}
		if n > MaxExtractedFileBytes {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新包中单文件体积超出安全上限。", zf.Name)
		}
		totalExtracted += n
		if totalExtracted > MaxExtractedTotalBytes {
			return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新包解压总体积超出安全上限。", zf.Name)
		}

		fileCount++
		if lower == "omniforge.exe" && n > 0 {
			hasMainExe = true
		} else if strings.HasPrefix(lower, "plugins/") && strings.HasSuffix(lower, ".exe") {
			plugins = append(plugins, path.Base(cleaned))
		}
	}

	if !hasMainExe {
		return 0, nil, apperr.New(apperr.CodeCorruptedInput, "更新压缩包中缺少有效的 OmniForge.exe 主程序。", zipPath)
	}
	sort.Strings(plugins)
	return fileCount, plugins, nil
}

func defaultHTTPClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = sysinfo.SystemProxyURL
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("redirect limit exceeded")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("refusing insecure redirect from https to %s", req.URL.Scheme)
			}
			return nil
		},
	}
}

func userAgent(ver string) string {
	v := strings.TrimSpace(ver)
	if v == "" {
		v = "0.0.0-dev"
	}
	return "OmniForge/" + v
}

func formatMiB(b int64) string {
	if b <= 0 {
		return "未知大小"
	}
	return fmt.Sprintf("%.2f MiB", float64(b)/(1024*1024))
}
