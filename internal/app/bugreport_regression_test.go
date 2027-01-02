package app

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/updater"
)

func TestBug001SMTPSessionTimeoutDoesNotHang(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer ln.Close()

	// Accept connection and intentionally send nothing (simulate hung SMTP server).
	accepted := make(chan net.Conn, 1)
	go func() {
		if c, aErr := ln.Accept(); aErr == nil {
			accepted <- c
		}
	}()
	defer func() {
		select {
		case c := <-accepted:
			_ = c.Close()
		default:
		}
	}()

	prevTimeout := feedbackSMTPSessionTimeout
	feedbackSMTPSessionTimeout = 350 * time.Millisecond
	defer func() { feedbackSMTPSessionTimeout = prevTimeout }()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	start := time.Now()
	err = sendSMTPSecure(FeedbackSMTPConfig{
		Host:        host,
		Port:        port,
		Username:    "u@example.com",
		Password:    "secret",
		FromAddress: "u@example.com",
		UseTLS:      false,
	}, FeedbackDeveloperEmail, []byte("Subject: test\r\n\r\nhello"))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from hung SMTP server")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("SMTP timeout took too long: %v (expected < 3s)", elapsed)
	}
}

func TestBug005And016FeedbackWithoutLogsAndMissingAttachment(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	svc.urlOpener = func(string) error { return nil }
	svc.feedbackSMTPSender = func(FeedbackSMTPConfig, string, []byte) error { return nil }

	// BUG-005: Gmail without logs must NOT mention "."
	rGmail := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "suggestion",
		Channel:        "email_gmail",
		Title:          "无日志 Gmail 测试",
		Description:    "只发送文字建议",
		IncludeAllLogs: false,
	})
	if !rGmail.OK {
		t.Fatalf("email_gmail failed: %+v", rGmail)
	}
	for _, step := range rGmail.Data.NextSteps {
		if strings.Contains(step, "将 . 拖入") {
			t.Fatalf("Gmail nextSteps still references bogus '.' filename: %q", step)
		}
	}

	// BUG-005: SMTP without logs must NOT claim attachment included
	rSMTP := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind:           "suggestion",
		Channel:        "email_smtp",
		Title:          "无日志 SMTP 测试",
		Description:    "只发送文字建议",
		IncludeAllLogs: false,
		SMTPConfig: &FeedbackSMTPConfig{
			Host:     "smtp.example.com",
			Port:     465,
			Username: "u@example.com",
			Password: "pwd",
			UseTLS:   true,
		},
	})
	if !rSMTP.OK {
		t.Fatalf("email_smtp failed: %+v", rSMTP)
	}
	if strings.Contains(rSMTP.Data.Summary, "已附带全量日志压缩包") {
		t.Fatalf("SMTP summary falsely claimed attachment when includeAllLogs=false: %s", rSMTP.Data.Summary)
	}

	// BUG-016: missing attachment file must fail explicitly instead of silently sending without attachment
	errMissing := svc.submitFeedbackViaSMTP(
		FeedbackSMTPConfig{
			Host:     "smtp.example.com",
			Port:     465,
			Username: "u@example.com",
			Password: "pwd",
			UseTLS:   true,
		},
		FeedbackSubmissionRequest{Kind: "bug", Title: "missing zip", IncludeAllLogs: true},
		&feedbackBundleStats{ZipPath: filepath.Join(dataRoot, "feedback", "does-not-exist.zip"), ReportMarkdown: "body"},
	)
	if errMissing == nil {
		t.Fatal("expected error when SMTP attachment zip cannot be read")
	}
}

func TestBug009UTF8SafeTailAndBug015UniqueFeedbackCleanup(t *testing.T) {
	// BUG-009: tailUTF8Safe must never split multi-byte UTF-8 runes
	cn := strings.Repeat("中文日志测试", 50)
	for capBytes := 1; capBytes <= 20; capBytes++ {
		out := tailUTF8Safe(cn, capBytes)
		if !utf8.ValidString(out) {
			t.Fatalf("tailUTF8Safe produced invalid UTF-8 for cap=%d: %q", capBytes, out)
		}
		if len(out) > capBytes {
			t.Fatalf("tailUTF8Safe exceeded cap=%d: len=%d", capBytes, len(out))
		}
	}

	// BUG-015: two back-to-back feedback submissions get unique zip paths and appear in data_cleanup
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	svc.urlOpener = func(string) error { return nil }
	svc.fileRevealer = func(string) error { return nil }

	s1 := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind: "bug", Channel: "github", Title: "t1", Description: "d1", IncludeAllLogs: true,
	})
	s2 := svc.SubmitFeedback(FeedbackSubmissionRequest{
		Kind: "bug", Channel: "github", Title: "t2", Description: "d2", IncludeAllLogs: true,
	})
	if !s1.OK || !s2.OK {
		t.Fatalf("feedback submits failed: s1=%+v s2=%+v", s1, s2)
	}
	if s1.Data.BundleZipPath == s2.Data.BundleZipPath {
		t.Fatalf("same-second feedback zips collided: %s", s1.Data.BundleZipPath)
	}

	cleanup := svc.InspectDataCleanup()
	if !cleanup.OK {
		t.Fatalf("InspectDataCleanup failed: %+v", cleanup)
	}
	foundFeedbackBucket := false
	for _, b := range cleanup.Data.Buckets {
		if b.ID == "feedback" && b.FileCount >= 2 {
			foundFeedbackBucket = true
		}
	}
	if !foundFeedbackBucket {
		t.Fatalf("expected feedback cleanup bucket with >=2 files, got %+v", cleanup.Data.Buckets)
	}
}

func TestBug002SchemeRunCommandInspectionAndBug022StaleStateCleanup(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	rawYAML := `schema_version: 1
meta:
  name: "测试外部命令确认"
  author: "tester"
  version: "1.0.0"
pipeline:
  - step: run_command
    params:
      cmd: cmd.exe
      args: ["/c", "echo", "hello"]
`
	insp := svc.InspectSchemeRunCommands("", rawYAML)
	if !insp.OK || len(insp.Data) != 1 || !strings.Contains(insp.Data[0], "cmd.exe /c echo hello") {
		t.Fatalf("unexpected InspectSchemeRunCommands result: %+v", insp)
	}

	// BUG-022: DownloadUpdate clears stale update_state.json before submitting
	stagingDir, err := svc.ensureInternalDir("update_staging")
	if err != nil {
		t.Fatal(err)
	}
	statePath := updater.StateFilePath(stagingDir)
	if err := os.WriteFile(statePath, []byte(`{"phase":"verified"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Trigger DownloadUpdate with a fast-failing URL so it runs past precheck and clears stale state.
	svc.updateDownloadOpts = &updater.DownloadOptions{
		InstallDir:  t.TempDir(),
		DataRoot:    dataRoot,
		StagingRoot: stagingDir,
	}
	dl := svc.DownloadUpdate(updater.DownloadRequest{
		Version:          "9.9.9",
		Tag:              "v9.9.9",
		AssetName:        "OmniForge-v9.9.9-win-x64.zip",
		AssetDownloadURL: "https://127.0.0.1:1/nope.zip",
		ChecksumsURL:     "https://127.0.0.1:1/SHA256SUMS.txt",
	})
	if !dl.OK {
		t.Fatalf("DownloadUpdate submit failed: %+v", dl)
	}
	// Stale verified state file must have been cleared synchronously at submit time.
	if raw, rErr := os.ReadFile(statePath); rErr == nil && strings.Contains(string(raw), `"verified"`) {
		t.Fatalf("stale verified update_state.json was not cleared before re-download")
	}
}

func TestBug026RunCommandTemplateHintAndLegacyCheckpointBlocked(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	rawYAML := `schema_version: 1
meta:
  name: "模板变量命令方案"
  author: "tester"
  version: "1.0.0"
pipeline:
  - step: run_command
    params:
      cmd: cmd.exe
      args: ["/c", "echo", "${model}"]
`
	insp := svc.InspectSchemeRunCommands("", rawYAML)
	if !insp.OK || len(insp.Data) != 1 || !strings.Contains(insp.Data[0], "含模板变量") {
		t.Fatalf("expected template variable hint in InspectSchemeRunCommands, got %+v", insp)
	}

	// Simulate a legacy v2.0.21 checkpoint saved WITHOUT confirmRunCommand=true.
	outDir := filepath.Join(t.TempDir(), "legacy-run")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyCP := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            "cp-legacy-unconfirmed",
		Kind:          checkpoint.KindSchemeRun,
		Title:         "Legacy Scheme Run",
		OutputDir:     outDir,
		Params: map[string]any{
			"rawYaml": rawYAML,
		},
		Status: checkpoint.StatusInterrupted,
	}
	if err := svc.checkpoints.Save(legacyCP); err != nil {
		t.Fatalf("save legacy checkpoint failed: %v", err)
	}
	res := svc.ResumeTaskCheckpoint(legacyCP.ID)
	if res.OK || res.Error == nil {
		t.Fatalf("expected legacy unconfirmed run_command checkpoint to be blocked on resume, got %+v", res)
	}
}
