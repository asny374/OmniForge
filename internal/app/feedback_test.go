package app

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/settings"
)

func TestUserActionLoggingAndRedaction(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	res1 := svc.LogUserAction("点击「开始移植」", "data-porting-action=run-all", "board=demo")
	if !res1.OK || !res1.Data {
		t.Fatalf("LogUserAction failed: %+v", res1)
	}

	resBatch := svc.LogUserActionBatch([]UserActionEvent{
		{Action: "切换工作区：settings", Target: "nav:zone", Detail: "from=projects to=settings"},
		{Action: "保存设置", Target: "settings", Detail: "password=supersecret123"},
		{Action: "   ", Target: "ignored"},
	})
	if !resBatch.OK || resBatch.Data != 2 {
		t.Fatalf("expected 2 batch events recorded, got %+v", resBatch)
	}

	entries, qErr := svc.logger.Query(applog.Filter{Tag: "user_action", Limit: 50})
	if qErr != nil {
		t.Fatalf("Query failed: %v", qErr)
	}
	if len(entries) < 3 {
		t.Fatalf("expected at least 3 user_action entries, got %d", len(entries))
	}
	foundRedacted := false
	for _, e := range entries {
		if e.Source != "user" || e.Tag != "user_action" {
			t.Fatalf("unexpected entry source/tag: %+v", e)
		}
		if strings.Contains(e.Detail, "supersecret123") {
			t.Fatalf("secret leaked in user action log: %s", e.Detail)
		}
		if strings.Contains(e.Message, "保存设置") {
			foundRedacted = true
		}
	}
	if !foundRedacted {
		t.Fatal("expected batch user action entry to be present")
	}
}

func TestFeedbackPreviewAndGitHubBrowserFlowIncludesAllLogs(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	// Create 7 rotated log files (> diagMaxLogFiles=5) to prove feedback bundles ALL logs.
	logDir := svc.logger.LogDir()
	for i := 1; i <= 7; i++ {
		p := filepath.Join(logDir, "omniforge-2026-12-0"+string(rune('0'+i))+".log")
		if err := os.WriteFile(p, []byte("rotated log content "+string(rune('0'+i))+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Seed a device log too
	devDir := filepath.Join(dataRoot, "device-logs")
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "logcat-test.log"), []byte("E/AndroidRuntime: test crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc.LogUserAction("点击「反馈按钮」", "feedback", "test")

	prev := svc.PreviewFeedbackBundle()
	if !prev.OK {
		t.Fatalf("PreviewFeedbackBundle failed: %+v", prev)
	}
	if prev.Data.AppLogFileCount < 8 {
		t.Fatalf("expected >=8 app log files (7 seeded + active), got %d", prev.Data.AppLogFileCount)
	}
	if prev.Data.DeviceLogFileCount != 1 {
		t.Fatalf("expected 1 device log, got %d", prev.Data.DeviceLogFileCount)
	}
	if prev.Data.UserActionCount < 1 {
		t.Fatalf("expected >=1 user action, got %d", prev.Data.UserActionCount)
	}
	if prev.Data.TargetEmail != FeedbackDeveloperEmail {
		t.Fatalf("unexpected target email: %s", prev.Data.TargetEmail)
	}

	var openedURL string
	var revealedPath string
	svc.urlOpener = func(u string) error {
		openedURL = u
		return nil
	}
	svc.fileRevealer = func(p string) error {
		revealedPath = p
		return nil
	}

	sub := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:             "bug",
		Channel:          "github",
		Title:            "Super 回打包测试问题",
		Description:      "详细问题描述文本",
		StepsToReproduce: "1. 点击按钮",
		IncludeAllLogs:   true,
	})
	if !sub.OK || !sub.Data.Success {
		t.Fatalf("SubmitFeedback github failed: %+v", sub)
	}
	if !strings.HasPrefix(openedURL, FeedbackGitHubIssuesURL) {
		t.Fatalf("unexpected opened GitHub URL: %s", openedURL)
	}
	if revealedPath == "" || revealedPath != sub.Data.BundleZipPath {
		t.Fatalf("expected Explorer reveal for %s, got %s", sub.Data.BundleZipPath, revealedPath)
	}
	if sub.Data.IncludedLogFiles < 8 {
		t.Fatalf("expected >=8 included log files in feedback zip, got %d", sub.Data.IncludedLogFiles)
	}

	// Inspect ZIP contents to verify all logs + user-actions.log are present
	zr, err := zip.OpenReader(sub.Data.BundleZipPath)
	if err != nil {
		t.Fatalf("open feedback zip: %v", err)
	}
	defer zr.Close()

	names := make(map[string]bool)
	logFilesInZip := 0
	for _, f := range zr.File {
		names[f.Name] = true
		if strings.HasPrefix(f.Name, "logs/") {
			logFilesInZip++
		}
	}
	for _, reqName := range []string{"feedback-report.md", "user-actions.log", "ring-entries.json", "tasks-snapshot.json", "runtime-env.json", "device-logs/logcat-test.log"} {
		if !names[reqName] {
			t.Fatalf("missing expected entry %q in feedback zip", reqName)
		}
	}
	if logFilesInZip < 8 {
		t.Fatalf("expected >=8 logs/* entries in feedback zip, got %d", logFilesInZip)
	}
}

func TestFeedbackGitHubAPIDirectUploadWithSecretGist(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	svc.LogUserAction("打开移植看板", "nav:zone", "porting")

	var gistReceived map[string]any
	var issueReceived map[string]any
	var authHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/gists":
			_ = json.Unmarshal(body, &gistReceived)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"html_url": "https://gist.github.com/tester/secret12345",
			})
		case "/repos/" + FeedbackGitHubRepo + "/issues":
			_ = json.Unmarshal(body, &issueReceived)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"html_url": "https://github.com/asny374/OmniForge/issues/999",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc.feedbackAPIBase = srv.URL
	svc.feedbackHTTPClient = srv.Client()

	secretToken := "ghp_mockTokenNeverLogged987654"
	// First verify default UploadGist=false does NOT call /gists.
	resNoGist := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "suggestion",
		Channel:        "github_api",
		Title:          "不传 Gist 测试",
		Description:    "默认不上传 Secret Gist",
		IncludeAllLogs: true,
		UploadGist:     false,
		GitHubToken:    secretToken,
	})
	if !resNoGist.OK || !resNoGist.Data.Success {
		t.Fatalf("SubmitFeedback github_api without gist failed: %+v", resNoGist)
	}
	if gistReceived != nil || resNoGist.Data.UploadedGistURL != "" {
		t.Fatalf("expected no gist upload when UploadGist=false, got url=%q payload=%+v", resNoGist.Data.UploadedGistURL, gistReceived)
	}

	res := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "suggestion",
		Channel:        "github_api",
		Title:          "希望支持批量导出配方",
		Description:    "一次导出全部移植配方很方便",
		IncludeAllLogs: true,
		UploadGist:     true,
		GitHubToken:    secretToken,
	})
	if !res.OK || !res.Data.Success {
		t.Fatalf("SubmitFeedback github_api failed: %+v", res)
	}
	if authHeader != "Bearer "+secretToken {
		t.Fatalf("unexpected auth header: %q", authHeader)
	}
	if res.Data.CreatedIssueURL != "https://github.com/asny374/OmniForge/issues/999" {
		t.Fatalf("unexpected created issue URL: %s", res.Data.CreatedIssueURL)
	}
	if res.Data.UploadedGistURL != "https://gist.github.com/tester/secret12345" {
		t.Fatalf("unexpected gist URL: %s", res.Data.UploadedGistURL)
	}
	if pub, ok := gistReceived["public"].(bool); !ok || pub {
		t.Fatalf("expected secret gist (public=false), got %+v", gistReceived["public"])
	}
	issueBody, _ := issueReceived["body"].(string)
	if !strings.Contains(issueBody, "https://gist.github.com/tester/secret12345") {
		t.Fatalf("expected gist URL in issue body, got: %s", issueBody)
	}

	// Ensure token is NEVER written to app logs
	allEntries, _ := svc.logger.Query(applog.Filter{Limit: 200})
	for _, e := range allEntries {
		if strings.Contains(e.Message, secretToken) || strings.Contains(e.Detail, secretToken) {
			t.Fatalf("GitHub token leaked into app logs!")
		}
	}
}

func TestFeedbackEmailChannelsAndSMTPAttachment(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	svc.LogUserAction("点击「检查更新」", "settings", "updates")

	var openedMailto string
	var openedGmail string
	var revealed string
	svc.mailtoOpener = func(u string) error {
		openedMailto = u
		return nil
	}
	svc.urlOpener = func(u string) error {
		openedGmail = u
		return nil
	}
	svc.fileRevealer = func(p string) error {
		revealed = p
		return nil
	}

	// 1. Default mail client (mailto:)
	r1 := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "bug",
		Channel:        "email_client",
		Title:          "邮件反馈测试",
		Description:    "测试邮件客户端通道",
		IncludeAllLogs: true,
	})
	if !r1.OK {
		t.Fatalf("email_client failed: %+v", r1)
	}
	if !strings.HasPrefix(openedMailto, "mailto:"+FeedbackDeveloperEmail+"?") {
		t.Fatalf("unexpected mailto URL: %s", openedMailto)
	}
	if revealed != r1.Data.BundleZipPath {
		t.Fatalf("expected bundle revealed in Explorer")
	}

	// 2. Gmail web compose
	r2 := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "suggestion",
		Channel:        "email_gmail",
		Title:          "Gmail 网页建议",
		Description:    "测试 Gmail 网页发信",
		IncludeAllLogs: true,
	})
	if !r2.OK {
		t.Fatalf("email_gmail failed: %+v", r2)
	}
	parsedGmail, err := url.Parse(openedGmail)
	if err != nil || parsedGmail.Host != "mail.google.com" || parsedGmail.Query().Get("to") != FeedbackDeveloperEmail {
		t.Fatalf("unexpected Gmail URL: %s", openedGmail)
	}

	// 3. Direct SMTP with full-log ZIP MIME attachment
	var sentTo string
	var sentRaw []byte
	svc.feedbackSMTPSender = func(cfg FeedbackSMTPConfig, to string, rawMsg []byte) error {
		sentTo = to
		sentRaw = append([]byte(nil), rawMsg...)
		return nil
	}
	smtpSecret := "app-pass-never-logged-777"
	r3 := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "bug",
		Channel:        "email_smtp",
		Title:          "SMTP 直发测试",
		Description:    "测试自动附带全部日志 ZIP",
		IncludeAllLogs: true,
		SMTPConfig: &FeedbackSMTPConfig{
			Host:     "smtp.gmail.com",
			Port:     465,
			Username: "sender@example.com",
			Password: smtpSecret,
			UseTLS:   true,
		},
	})
	if !r3.OK || !r3.Data.Success {
		t.Fatalf("email_smtp failed: %+v", r3)
	}
	if sentTo != FeedbackDeveloperEmail {
		t.Fatalf("expected recipient %s, got %s", FeedbackDeveloperEmail, sentTo)
	}
	msgStr := string(sentRaw)
	if !strings.Contains(msgStr, "To: "+FeedbackDeveloperEmail) || !strings.Contains(msgStr, "Content-Type: application/zip;") {
		t.Fatalf("expected MIME email with zip attachment to %s", FeedbackDeveloperEmail)
	}

	// Verify base64 zip attachment decodes cleanly as a valid ZIP archive
	idx := strings.Index(msgStr, "Content-Disposition: attachment;")
	if idx < 0 {
		t.Fatal("missing Content-Disposition attachment header")
	}
	rest := msgStr[idx:]
	b64Start := strings.Index(rest, "\r\n\r\n")
	if b64Start < 0 {
		t.Fatal("malformed MIME attachment part")
	}
	b64Part := rest[b64Start+4:]
	if endIdx := strings.Index(b64Part, "\r\n--OmniForgeFeedbackBoundary_"); endIdx > 0 {
		b64Part = b64Part[:endIdx]
	}
	cleanedB64 := strings.ReplaceAll(strings.ReplaceAll(b64Part, "\r", ""), "\n", "")
	zipBytes, err := base64.StdEncoding.DecodeString(cleanedB64)
	if err != nil {
		t.Fatalf("failed to decode base64 zip attachment: %v", err)
	}
	if _, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes))); err != nil {
		t.Fatalf("decoded SMTP attachment is not a valid zip: %v", err)
	}

	// Ensure SMTP password is NEVER logged
	allEntries, _ := svc.logger.Query(applog.Filter{Limit: 200})
	for _, e := range allEntries {
		if strings.Contains(e.Message, smtpSecret) || strings.Contains(e.Detail, smtpSecret) {
			t.Fatalf("SMTP password leaked into app logs!")
		}
	}
}

func TestSettingsUpdatesAndOnboardingPersistence(t *testing.T) {
	baseDir := filepath.Join(t.TempDir(), "OmniForge_Data")
	cfgPath := filepath.Join(baseDir, "config", "settings.yaml")

	mgr, err := settings.LoadOrCreate(cfgPath, baseDir)
	if err != nil {
		t.Fatalf("LoadOrCreate failed: %v", err)
	}
	cur := mgr.Get()
	if !cur.Updates.CheckOnStartup || !cur.Updates.AutoPromptOnNewVersion || cur.Updates.PeriodicCheckHours != 6 {
		t.Fatalf("unexpected default update settings: %+v", cur.Updates)
	}
	if cur.Onboarding.Completed {
		t.Fatalf("expected fresh install onboarding.completed=false")
	}

	cur.Updates.PeriodicCheckHours = 12
	cur.Updates.SkippedVersion = "2.1.0"
	cur.Onboarding.Completed = true
	cur.Onboarding.CompletedVersion = "2.0.21"
	if _, err := mgr.Update(cur); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	mgr2, err := settings.LoadOrCreate(cfgPath, baseDir)
	if err != nil {
		t.Fatalf("reload LoadOrCreate failed: %v", err)
	}
	reloaded := mgr2.Get()
	if reloaded.Updates.PeriodicCheckHours != 12 || reloaded.Updates.SkippedVersion != "2.1.0" {
		t.Fatalf("update preferences not persisted: %+v", reloaded.Updates)
	}
	if !reloaded.Onboarding.Completed || reloaded.Onboarding.CompletedVersion != "2.0.21" {
		t.Fatalf("onboarding state not persisted: %+v", reloaded.Onboarding)
	}
}
