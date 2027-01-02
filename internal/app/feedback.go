package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

const (
	FeedbackGitHubRepo             = "asny374/OmniForge"
	FeedbackGitHubIssuesURL        = "https://github.com/asny374/OmniForge/issues/new"
	FeedbackDeveloperEmail         = "asny374yx@gmail.com"
	feedbackDefaultAPIBase         = "https://api.github.com"
	feedbackMaxAppLogFileBytes     = 20 << 20 // 20 MiB cap per rotated log file
	feedbackMaxDeviceLogFiles      = 5
	feedbackMaxDeviceLogFileBytes  = 4 << 20 // 4 MiB cap per device log
	feedbackMaxGistFileBytes       = 1 << 20 // 1 MiB cap per gist text file
	feedbackMaxGistTotalBytes      = 4 << 20 // 4 MiB total gist text cap
	feedbackMaxSMTPAttachmentBytes = 20 << 20
	feedbackMaxBrowserBodyRunes    = 3600
	feedbackMaxMailtoBodyRunes     = 1400
)

var (
	feedbackSMTPSessionTimeout = 60 * time.Second
	feedbackZipSeq             atomic.Uint64
)

// FeedbackPreview summarizes all log files and runtime telemetry that will be packaged for feedback.
type FeedbackPreview struct {
	AppLogFileCount      int      `json:"appLogFileCount"`
	AppLogTotalBytes     int64    `json:"appLogTotalBytes"`
	RingEntryCount       int      `json:"ringEntryCount"`
	UserActionCount      int      `json:"userActionCount"`
	DeviceLogFileCount   int      `json:"deviceLogFileCount"`
	DeviceLogTotalBytes  int64    `json:"deviceLogTotalBytes"`
	TaskCount            int      `json:"taskCount"`
	EstimatedBundleFiles []string `json:"estimatedBundleFiles"`
	TargetGitHubURL      string                 `json:"targetGitHubUrl"`
	TargetEmail          string                 `json:"targetEmail"`
	RedactionNote        string                 `json:"redactionNote"`
	RedactionHits        applog.RedactionCounts `json:"redactionHits"`
}

// FeedbackSMTPConfig holds optional user-supplied SMTP credentials for direct email dispatch with full-log ZIP attachment.
// Credentials are never persisted to disk or written to logs.
type FeedbackSMTPConfig struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	FromAddress string `json:"fromAddress,omitempty"`
	UseTLS      bool   `json:"useTls"`
}

// FeedbackSubmissionRequest defines a user bug report or feature suggestion submission.
type FeedbackSubmissionRequest struct {
	Kind             string              `json:"kind"`    // "bug" | "suggestion"
	Channel          string              `json:"channel"` // "github" | "github_api" | "email_client" | "email_gmail" | "email_smtp"
	Title            string              `json:"title"`
	Description      string              `json:"description"`
	StepsToReproduce string              `json:"stepsToReproduce,omitempty"`
	Contact          string              `json:"contact,omitempty"`
	IncludeAllLogs   bool                `json:"includeAllLogs"`
	UploadGist       bool                `json:"uploadGist,omitempty"` // Explicit opt-in for uploading logs as Secret Gist on github_api
	GitHubToken      string              `json:"githubToken,omitempty"`
	SMTPConfig       *FeedbackSMTPConfig `json:"smtpConfig,omitempty"`
}

// FeedbackSubmissionResult describes the outcome of packaging logs and dispatching feedback.
type FeedbackSubmissionResult struct {
	Channel           string   `json:"channel"`
	Kind              string   `json:"kind"`
	Success           bool     `json:"success"`
	Summary           string   `json:"summary"`
	BundleZipPath     string   `json:"bundleZipPath,omitempty"`
	BundleSizeBytes   int64    `json:"bundleSizeBytes,omitempty"`
	IncludedLogFiles  int      `json:"includedLogFiles"`
	IncludedEntries   int      `json:"includedEntries"`
	UserActionEntries int      `json:"userActionEntries"`
	CreatedIssueURL   string   `json:"createdIssueUrl,omitempty"`
	UploadedGistURL   string   `json:"uploadedGistUrl,omitempty"`
	OpenedURL         string   `json:"openedUrl,omitempty"`
	ClipboardText     string   `json:"clipboardText"`
	NextSteps         []string `json:"nextSteps,omitempty"`
}

type feedbackBundleStats struct {
	ZipPath            string
	ZipSizeBytes       int64
	IncludedLogFiles   int
	IncludedDeviceLogs int
	IncludedEntries    int
	UserActionEntries  int
	ReportMarkdown     string
	RecentActionsText  string
	RecentErrorsText   string
	GistFiles          map[string]string
}

func (s *Service) allFeedbackAppLogPaths() []string {
	recent := s.logger.RecentLogFiles()
	used := make(map[string]bool, len(recent))
	out := make([]string, 0, len(recent))
	for _, p := range recent {
		base := filepath.Base(p)
		if base == "" || base == "." || base == ".." || used[strings.ToLower(base)] {
			continue
		}
		used[strings.ToLower(base)] = true
		out = append(out, p)
	}
	return out
}

func (s *Service) recentFeedbackDeviceLogPaths() []string {
	dir := filepath.Join(s.dataRoot, "device-logs")
	if safepath.CheckNoLinks(dir) != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type devLogItem struct {
		path    string
		modTime time.Time
	}
	var items []devLogItem
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		full := filepath.Join(dir, ent.Name())
		if safepath.CheckNoLinks(full) != nil {
			continue
		}
		st, err := os.Lstat(full)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		items = append(items, devLogItem{path: full, modTime: st.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].modTime.After(items[j].modTime)
	})
	if len(items) > feedbackMaxDeviceLogFiles {
		items = items[:feedbackMaxDeviceLogFiles]
	}
	paths := make([]string, len(items))
	for i, it := range items {
		paths[i] = it.path
	}
	return paths
}

// PreviewFeedbackBundle inspects all application logs, user action records, and device logs
// that will be bundled when submitting feedback.
func (s *Service) PreviewFeedbackBundle() Response[FeedbackPreview] {
	entries, err := s.logger.Query(applog.Filter{Limit: 10000})
	if err != nil {
		return errResp[FeedbackPreview](s.logger, "feedback", err)
	}
	userActions := 0
	for _, e := range entries {
		if isUserActionEntry(e) {
			userActions++
		}
	}

	appLogPaths := s.allFeedbackAppLogPaths()
	var appLogTotal int64
	bundleFiles := []string{
		"feedback-report.md",
		"runtime-env.json",
		"user-actions.log",
		"ring-entries.json",
		"tasks-snapshot.json",
	}
	for _, p := range appLogPaths {
		if st, sErr := os.Stat(p); sErr == nil {
			appLogTotal += st.Size()
		}
		bundleFiles = append(bundleFiles, "logs/"+filepath.Base(p))
	}

	devLogPaths := s.recentFeedbackDeviceLogPaths()
	var devLogTotal int64
	for _, p := range devLogPaths {
		if st, sErr := os.Stat(p); sErr == nil {
			devLogTotal += st.Size()
		}
		bundleFiles = append(bundleFiles, "device-logs/"+filepath.Base(p))
	}

	var tasks []taskqueue.TaskSnapshot
	if s.queue != nil {
		tasks = s.queue.List()
	}
	var hits applog.RedactionCounts
	accumulateEntryRedactionHits(&hits, entries)
	accumulateTaskRedactionHits(&hits, tasks)
	for _, p := range appLogPaths {
		accumulateFileRedactionHits(&hits, p, feedbackMaxAppLogFileBytes)
	}
	for _, p := range devLogPaths {
		accumulateFileRedactionHits(&hits, p, feedbackMaxDeviceLogFileBytes)
	}

	return okResp(FeedbackPreview{
		AppLogFileCount:      len(appLogPaths),
		AppLogTotalBytes:     appLogTotal,
		RingEntryCount:       len(entries),
		UserActionCount:      userActions,
		DeviceLogFileCount:   len(devLogPaths),
		DeviceLogTotalBytes:  devLogTotal,
		TaskCount:            len(tasks),
		EstimatedBundleFiles: bundleFiles,
		TargetGitHubURL:      "https://github.com/" + FeedbackGitHubRepo + "/issues",
		TargetEmail:          FeedbackDeveloperEmail,
		RedactionNote:        "打包/上传前自动脱敏本机路径（%USERPROFILE%）、密码/Token、ro.serialno、IMEI/MEID、IP、Wi-Fi SSID 与邮箱。",
		RedactionHits:        hits,
	})
}

func isUserActionEntry(e applog.Entry) bool {
	return strings.EqualFold(e.Tag, "user_action") || strings.EqualFold(e.Source, "user")
}

// RevealFileInExplorer highlights an existing file inside Windows Explorer.
func (s *Service) RevealFileInExplorer(filePath string) Response[string] {
	cleaned := filepath.Clean(strings.TrimSpace(filePath))
	if cleaned == "" || cleaned == "." {
		return errResp[string](s.logger, "feedback", apperr.New(apperr.CodeInvalidPath, "文件路径不能为空。", "empty filePath"))
	}
	s.updateMu.Lock()
	revealer := s.fileRevealer
	s.updateMu.Unlock()
	if revealer == nil {
		revealer = sysinfo.RevealFileInExplorer
	}
	if err := revealer(cleaned); err != nil {
		return errResp[string](s.logger, "feedback", err)
	}
	return okResp(cleaned)
}

// SubmitFeedback packages all logs (when IncludeAllLogs is true) and dispatches feedback to GitHub or developer email.
func (s *Service) SubmitFeedback(req FeedbackSubmissionRequest) Response[FeedbackSubmissionResult] {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "suggestion" {
		kind = "bug"
	}
	req.Kind = kind

	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	switch channel {
	case "github", "github_api", "email_client", "email_gmail", "email_smtp":
	default:
		return errResp[FeedbackSubmissionResult](
			s.logger,
			"feedback",
			apperr.New(apperr.CodeInvalidPath, "不支持的反馈渠道。", fmt.Sprintf("channel=%q", req.Channel)),
		)
	}
	req.Channel = channel

	req.Title = strings.TrimSpace(req.Title)
	req.Description = strings.TrimSpace(req.Description)
	req.StepsToReproduce = strings.TrimSpace(req.StepsToReproduce)
	req.Contact = strings.TrimSpace(req.Contact)

	if req.Title == "" {
		return errResp[FeedbackSubmissionResult](s.logger, "feedback", apperr.New(apperr.CodeInvalidPath, "请填写反馈标题。", "empty title"))
	}
	if req.Description == "" {
		return errResp[FeedbackSubmissionResult](s.logger, "feedback", apperr.New(apperr.CodeInvalidPath, "请填写问题现象或功能建议详情。", "empty description"))
	}

	// REQ-11: Redact local paths, tokens, serials, IMEIs, IPs, SSIDs, and emails pasted into user feedback text.
	redactor := s.newDiagnosticRedactor()
	safeReq := req
	safeReq.Title = redactor.redactText(req.Title)
	safeReq.Description = redactor.redactText(req.Description)
	safeReq.StepsToReproduce = redactor.redactText(req.StepsToReproduce)

	s.logger.Info("feedback", fmt.Sprintf("开始准备反馈提交：[%s] %s（渠道=%s，附带全部日志=%v）", kindLabelCN(kind), safeReq.Title, channel, req.IncludeAllLogs), "")

	var bundle *feedbackBundleStats
	if req.IncludeAllLogs {
		feedbackDir := filepath.Join(s.dataRoot, "feedback")
		if err := os.MkdirAll(feedbackDir, 0o755); err != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建反馈日志目录。", feedbackDir, err))
		}
		zipName := fmt.Sprintf("omniforge-feedback-%s-%04x.zip", time.Now().Format("20060102-150405"), feedbackZipSeq.Add(1)&0xffff)
		zipPath := filepath.Join(feedbackDir, zipName)
		built, err := s.buildFeedbackBundleZip(zipPath, safeReq)
		if err != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", err)
		}
		bundle = built
	} else {
		envSnap := s.collectDiagnosticRuntimeEnv(redactor)
		reportMD := buildFeedbackMarkdownReport(safeReq, envSnap, "", "", 0, 0)
		bundle = &feedbackBundleStats{
			ReportMarkdown: reportMD,
		}
	}
	// Dispatch using redacted title/description across GitHub URL, GitHub API, mailto, Gmail, and SMTP.
	req.Title = safeReq.Title
	req.Description = safeReq.Description
	req.StepsToReproduce = safeReq.StepsToReproduce

	res := FeedbackSubmissionResult{
		Channel:           channel,
		Kind:              kind,
		Success:           true,
		BundleZipPath:     bundle.ZipPath,
		BundleSizeBytes:   bundle.ZipSizeBytes,
		IncludedLogFiles:  bundle.IncludedLogFiles,
		IncludedEntries:   bundle.IncludedEntries,
		UserActionEntries: bundle.UserActionEntries,
		ClipboardText:     bundle.ReportMarkdown,
	}

	switch channel {
	case "github":
		issueTitle := formatFeedbackTitle(kind, req.Title)
		label := "bug"
		if kind == "suggestion" {
			label = "enhancement"
		}
		bodyForURL := truncateRunesWithNote(bundle.ReportMarkdown, feedbackMaxBrowserBodyRunes, "\n\n> 注：完整日志与全部用户操作轨迹已打包至本地压缩包并复制到剪贴板，请直接拖入上方附件区或粘贴补充。")
		params := url.Values{}
		params.Set("labels", label)
		params.Set("title", issueTitle)
		params.Set("body", bodyForURL)
		targetURL := FeedbackGitHubIssuesURL + "?" + params.Encode()

		if openErr := s.openExternalFeedbackURL(targetURL); openErr != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", openErr)
		}
		if bundle.ZipPath != "" {
			_ = s.revealFeedbackFile(bundle.ZipPath)
		}
		res.OpenedURL = targetURL
		res.Summary = fmt.Sprintf("已打开 GitHub Issue 预填页面，并打包全部日志（%d 个日志文件 / %d 条记录）。", bundle.IncludedLogFiles, bundle.IncludedEntries)
		res.NextSteps = []string{
			"浏览器已预填标题、环境与关键日志摘要，请核对后点击 Submit new issue。",
		}
		if bundle.ZipPath != "" {
			res.NextSteps = append(res.NextSteps, fmt.Sprintf("已在资源管理器高亮定位全量日志包 %s，直接拖入 GitHub 文本框即可上传全部日志。", filepath.Base(bundle.ZipPath)))
		}
		return okResp(res)

	case "github_api":
		token := strings.TrimSpace(req.GitHubToken)
		if token == "" {
			return errResp[FeedbackSubmissionResult](
				s.logger,
				"feedback",
				apperr.New(apperr.CodeInvalidPath, "使用 GitHub API 直传模式时请填写 Personal Access Token（需具备 public_repo 权限，附带 Gist 全量日志需 gist 权限）。", "empty githubToken"),
			)
		}
		issueURL, gistURL, gistWarning, err := s.submitFeedbackViaGitHubAPI(token, req, bundle)
		if err != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", err)
		}
		res.CreatedIssueURL = issueURL
		res.UploadedGistURL = gistURL
		if gistURL != "" {
			res.Summary = fmt.Sprintf("已成功创建 GitHub Issue 并将全部日志上传至 Secret Gist（含 %d 个日志文件 / %d 条记录）。", bundle.IncludedLogFiles, bundle.IncludedEntries)
			res.NextSteps = []string{
				"Issue 链接：" + issueURL,
				"全量日志 Gist：" + gistURL,
			}
		} else {
			res.Summary = fmt.Sprintf("已成功创建 GitHub Issue（%s）。", issueURL)
			if gistWarning != "" {
				res.NextSteps = append(res.NextSteps, gistWarning)
			}
			if bundle.ZipPath != "" {
				res.NextSteps = append(res.NextSteps, fmt.Sprintf("本地全量日志包保存在：%s（可按需拖入 Issue 评论区）。", bundle.ZipPath))
			}
		}
		s.logger.Info("feedback", "已通过 GitHub API 创建反馈 Issue", fmt.Sprintf("issue=%s gist=%s", issueURL, gistURL))
		return okResp(res)

	case "email_client":
		subject := formatFeedbackTitle(kind, req.Title)
		bodyForMailto := truncateRunesWithNote(bundle.ReportMarkdown, feedbackMaxMailtoBodyRunes, "\n\n[注：完整日志已打包为 ZIP 压缩包并为您在资源管理器中选中，请直接拖入邮件附件发送。]")
		mailtoURL := buildMailtoURL(FeedbackDeveloperEmail, subject, bodyForMailto)

		if openErr := s.openFeedbackMailto(mailtoURL); openErr != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", openErr)
		}
		if bundle.ZipPath != "" {
			_ = s.revealFeedbackFile(bundle.ZipPath)
		}
		res.OpenedURL = mailtoURL
		res.Summary = fmt.Sprintf("已调用默认邮件客户端给 %s 写信，并定位全量日志压缩包。", FeedbackDeveloperEmail)
		res.NextSteps = []string{
			fmt.Sprintf("收件人已自动填入 %s，标题与摘要已预填。", FeedbackDeveloperEmail),
		}
		if bundle.ZipPath != "" {
			res.NextSteps = append(res.NextSteps, fmt.Sprintf("请将资源管理器中已选中的 %s 拖入邮件附件后点击发送。", filepath.Base(bundle.ZipPath)))
		}
		return okResp(res)

	case "email_gmail":
		subject := formatFeedbackTitle(kind, req.Title)
		bodyForGmail := truncateRunesWithNote(bundle.ReportMarkdown, feedbackMaxBrowserBodyRunes, "\n\n[注：完整日志已打包为 ZIP 压缩包并为您在资源管理器中选中，请直接拖入 Gmail 附件发送。]")
		params := url.Values{}
		params.Set("view", "cm")
		params.Set("fs", "1")
		params.Set("to", FeedbackDeveloperEmail)
		params.Set("su", subject)
		params.Set("body", bodyForGmail)
		gmailURL := "https://mail.google.com/mail/?" + params.Encode()

		if openErr := s.openExternalFeedbackURL(gmailURL); openErr != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", openErr)
		}
		if bundle.ZipPath != "" {
			_ = s.revealFeedbackFile(bundle.ZipPath)
		}
		res.OpenedURL = gmailURL
		if bundle.ZipPath != "" {
			res.Summary = fmt.Sprintf("已打开 Gmail 网页版撰写页（收件人 %s），并定位全量日志压缩包。", FeedbackDeveloperEmail)
			res.NextSteps = []string{
				fmt.Sprintf("请在打开的 Gmail 窗口中将 %s 拖入附件并发送。", filepath.Base(bundle.ZipPath)),
			}
		} else {
			res.Summary = fmt.Sprintf("已打开 Gmail 网页版撰写页（收件人 %s）。", FeedbackDeveloperEmail)
			res.NextSteps = []string{
				fmt.Sprintf("收件人已自动填入 %s，请核对内容后点击发送。", FeedbackDeveloperEmail),
			}
		}
		return okResp(res)

	case "email_smtp":
		if req.SMTPConfig == nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", apperr.New(apperr.CodeInvalidPath, "请填写发件邮箱 SMTP 服务器配置。", "nil smtpConfig"))
		}
		if err := s.submitFeedbackViaSMTP(*req.SMTPConfig, req, bundle); err != nil {
			return errResp[FeedbackSubmissionResult](s.logger, "feedback", err)
		}
		if bundle.ZipPath != "" {
			res.Summary = fmt.Sprintf("已通过 SMTP 直接发送反馈邮件至 %s（已附带全量日志压缩包）。", FeedbackDeveloperEmail)
			res.NextSteps = []string{
				fmt.Sprintf("邮件已发送至 %s。", FeedbackDeveloperEmail),
				fmt.Sprintf("本地备份日志包：%s", bundle.ZipPath),
			}
		} else {
			res.Summary = fmt.Sprintf("已通过 SMTP 直接发送反馈邮件至 %s。", FeedbackDeveloperEmail)
			res.NextSteps = []string{
				fmt.Sprintf("邮件已发送至 %s（未附带日志附件）。", FeedbackDeveloperEmail),
			}
		}
		s.logger.Info("feedback", fmt.Sprintf("已通过 SMTP 直发反馈至 %s", FeedbackDeveloperEmail), fmt.Sprintf("host=%s port=%d bundleSize=%d", req.SMTPConfig.Host, req.SMTPConfig.Port, bundle.ZipSizeBytes))
		return okResp(res)
	}

	return okResp(res)
}

func (s *Service) openExternalFeedbackURL(rawURL string) error {
	resp := s.OpenExternalURL(rawURL)
	if !resp.OK && resp.Error != nil {
		return apperr.New(resp.Error.Code, resp.Error.UserMessage, rawURL)
	}
	return nil
}

func (s *Service) openFeedbackMailto(mailtoURL string) error {
	s.updateMu.Lock()
	opener := s.mailtoOpener
	s.updateMu.Unlock()
	if opener != nil {
		return opener(mailtoURL)
	}
	return sysinfo.OpenMailtoURL(mailtoURL)
}

func (s *Service) revealFeedbackFile(filePath string) error {
	s.updateMu.Lock()
	revealer := s.fileRevealer
	s.updateMu.Unlock()
	if revealer != nil {
		return revealer(filePath)
	}
	return sysinfo.RevealFileInExplorer(filePath)
}

func kindLabelCN(kind string) string {
	if kind == "suggestion" {
		return "功能建议"
	}
	return "问题反馈"
}

func formatFeedbackTitle(kind, title string) string {
	prefix := "[Bug] "
	if kind == "suggestion" {
		prefix = "[建议] "
	}
	if strings.HasPrefix(title, "[") {
		return title
	}
	return prefix + title
}

func buildMailtoURL(to, subject, body string) string {
	// RFC 6068 uses %20 instead of '+' for spaces so mail clients render spaces cleanly.
	enc := func(v string) string {
		return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
	}
	return fmt.Sprintf("mailto:%s?subject=%s&body=%s", to, enc(subject), enc(body))
}

func truncateRunesWithNote(raw string, maxRunes int, note string) string {
	runes := []rune(raw)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return raw
	}
	return string(runes[:maxRunes]) + note
}

func buildFeedbackMarkdownReport(
	req FeedbackSubmissionRequest,
	env diagnosticRuntimeEnv,
	recentActions string,
	recentErrors string,
	logFileCount int,
	totalEntries int,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\n", kindLabelCN(req.Kind))
	fmt.Fprintf(&b, "**标题**：%s\n\n", req.Title)
	fmt.Fprintf(&b, "### 详细描述\n%s\n\n", req.Description)
	if req.StepsToReproduce != "" {
		heading := "复现步骤"
		if req.Kind == "suggestion" {
			heading = "期望效果 / 使用场景"
		}
		fmt.Fprintf(&b, "### %s\n%s\n\n", heading, req.StepsToReproduce)
	}
	if req.Contact != "" {
		fmt.Fprintf(&b, "**联系方式**：%s\n\n", req.Contact)
	}
	fmt.Fprintf(&b, "### 运行环境\n")
	fmt.Fprintf(&b, "- OmniForge 版本：`v%s`\n", env.AppVersion)
	fmt.Fprintf(&b, "- 系统架构：`%s/%s`（CPU %d 核）\n", env.GOOS, env.GOARCH, env.NumCPU)
	fmt.Fprintf(&b, "- Go 运行时：`%s`\n", env.GoVersion)
	fmt.Fprintf(&b, "- 日志级别：`%s` · 已打包日志文件：%d 个 · 内存日志：%d 条\n", env.LogLevel, logFileCount, totalEntries)
	fmt.Fprintf(&b, "- 生成时间：`%s`\n\n", env.GeneratedAt)

	if strings.TrimSpace(recentActions) != "" {
		fmt.Fprintf(&b, "### 最近用户操作轨迹\n```text\n%s\n```\n\n", strings.TrimSpace(recentActions))
	}
	if strings.TrimSpace(recentErrors) != "" {
		fmt.Fprintf(&b, "### 最近异常 / 警告日志\n```text\n%s\n```\n", strings.TrimSpace(recentErrors))
	}
	return b.String()
}

func (s *Service) buildFeedbackBundleZip(destPath string, req FeedbackSubmissionRequest) (*feedbackBundleStats, error) {
	entries, err := s.logger.Query(applog.Filter{Limit: 10000})
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []applog.Entry{}
	}

	redactor := s.newDiagnosticRedactor()
	redactedEntries := make([]applog.Entry, len(entries))
	var userActionLines []string
	var errorLines []string
	for i, e := range entries {
		e.Tag = redactor.redactText(e.Tag)
		e.ErrorCode = redactor.redactText(e.ErrorCode)
		e.Source = redactor.redactText(e.Source)
		e.TaskID = redactor.redactText(e.TaskID)
		e.Translation = redactor.redactText(e.Translation)
		e.Caller = redactor.redactText(e.Caller)
		e.Message = redactor.redactText(e.Message)
		e.Detail = redactor.redactText(e.Detail)
		redactedEntries[i] = e

		if isUserActionEntry(e) {
			userActionLines = append(userActionLines, e.FormatLine())
		}
		if e.Level == applog.LevelError || e.Level == applog.LevelWarn {
			errorLines = append(errorLines, e.FormatLine())
		}
	}

	var tasks []taskqueue.TaskSnapshot
	if s.queue != nil {
		tasks = s.queue.List()
	}
	if tasks == nil {
		tasks = []taskqueue.TaskSnapshot{}
	}
	redactedTasks := make([]taskqueue.TaskSnapshot, len(tasks))
	for i, t := range tasks {
		t.ID = redactor.redactText(t.ID)
		t.Kind = redactor.redactText(t.Kind)
		t.Title = redactor.redactText(t.Title)
		t.StageText = redactor.redactText(t.StageText)
		if t.PublicError != nil {
			pe := *t.PublicError
			pe.Code = redactor.redactText(pe.Code)
			pe.RuleID = redactor.redactText(pe.RuleID)
			pe.UserMessage = redactor.redactText(pe.UserMessage)
			t.PublicError = &pe
		}
		t.ResultData = nil
		redactedTasks[i] = t
	}

	envSnap := s.collectDiagnosticRuntimeEnv(redactor)
	appLogPaths := s.allFeedbackAppLogPaths()
	devLogPaths := s.recentFeedbackDeviceLogPaths()

	recentActions := tailLines(userActionLines, 40)
	recentErrors := tailLines(errorLines, 40)
	reportMD := buildFeedbackMarkdownReport(req, envSnap, recentActions, recentErrors, len(appLogPaths), len(redactedEntries))

	parentDir := filepath.Dir(destPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建反馈日志目录。", parentDir, err)
	}
	tmpFile, err := os.CreateTemp(parentDir, ".omniforge-feedback-*.zip.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建临时反馈日志包。", parentDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)

	if err := writeTextZipEntry(zw, "feedback-report.md", reportMD); err != nil {
		_ = zw.Close()
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入反馈说明失败。", destPath, err)
	}
	userActionsFull := strings.Join(userActionLines, "\n")
	if userActionsFull == "" {
		userActionsFull = "(当前会话尚无用户操作记录)\n"
	} else {
		userActionsFull += "\n"
	}
	if err := writeTextZipEntry(zw, "user-actions.log", userActionsFull); err != nil {
		_ = zw.Close()
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入用户操作日志失败。", destPath, err)
	}
	if err := writeJSONZipEntry(zw, "ring-entries.json", redactedEntries); err != nil {
		_ = zw.Close()
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入内存日志记录失败。", destPath, err)
	}
	if err := writeJSONZipEntry(zw, "tasks-snapshot.json", redactedTasks); err != nil {
		_ = zw.Close()
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入任务快照失败。", destPath, err)
	}
	if err := writeJSONZipEntry(zw, "runtime-env.json", envSnap); err != nil {
		_ = zw.Close()
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入运行环境失败。", destPath, err)
	}

	gistFiles := make(map[string]string)
	gistBytesUsed := 0
	addGistFile := func(name, content string) {
		if strings.TrimSpace(content) == "" || gistBytesUsed >= feedbackMaxGistTotalBytes {
			return
		}
		if len(content) > feedbackMaxGistFileBytes {
			// Keep the tail (most recent entries) aligned to a valid UTF-8 rune boundary.
			content = "...(earlier lines omitted for Gist size cap; full file is inside local ZIP)\n" + tailUTF8Safe(content, feedbackMaxGistFileBytes)
		}
		remaining := feedbackMaxGistTotalBytes - gistBytesUsed
		if len(content) > remaining {
			content = "...(truncated for Gist total size cap)\n" + tailUTF8Safe(content, remaining)
		}
		gistFiles[name] = content
		gistBytesUsed += len(content)
	}
	addGistFile("00-feedback-report.md", reportMD)
	addGistFile("01-user-actions.log", userActionsFull)
	if envJSON, jErr := json.MarshalIndent(envSnap, "", "  "); jErr == nil {
		addGistFile("02-runtime-env.json", string(envJSON))
	}

	includedAppLogs := 0
	for _, logPath := range appLogPaths {
		base := filepath.Base(logPath)
		text, rErr := readRedactedTextFile(logPath, feedbackMaxAppLogFileBytes, redactor)
		if rErr != nil {
			continue
		}
		if wErr := writeTextZipEntry(zw, "logs/"+base, text); wErr == nil {
			includedAppLogs++
			addGistFile("log-"+base, text)
		}
	}

	includedDevLogs := 0
	for _, devPath := range devLogPaths {
		base := filepath.Base(devPath)
		text, rErr := readRedactedTextFile(devPath, feedbackMaxDeviceLogFileBytes, redactor)
		if rErr != nil {
			continue
		}
		if wErr := writeTextZipEntry(zw, "device-logs/"+base, text); wErr == nil {
			includedDevLogs++
		}
	}

	if err := zw.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "封装反馈日志包失败。", destPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭临时反馈日志包失败。", destPath, err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "无法保存反馈日志包。", destPath, err)
	}
	committed = true

	var zipSize int64
	if st, sErr := os.Stat(destPath); sErr == nil {
		zipSize = st.Size()
	}

	return &feedbackBundleStats{
		ZipPath:            destPath,
		ZipSizeBytes:       zipSize,
		IncludedLogFiles:   includedAppLogs,
		IncludedDeviceLogs: includedDevLogs,
		IncludedEntries:    len(redactedEntries),
		UserActionEntries:  len(userActionLines),
		ReportMarkdown:     reportMD,
		RecentActionsText:  recentActions,
		RecentErrorsText:   recentErrors,
		GistFiles:          gistFiles,
	}, nil
}

func writeTextZipEntry(zw *zip.Writer, name, content string) error {
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: time.Now(),
	}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}

func readRedactedTextFile(srcPath string, maxBytes int64, redactor *diagnosticRedactor) (string, error) {
	if err := safepath.CheckNoLinks(srcPath); err != nil {
		return "", err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file")
	}
	var r io.Reader = f
	truncatedPrefix := ""
	seeked := false
	if maxBytes > 0 && st.Size() > maxBytes {
		// Read the tail (latest logs) when file exceeds maxBytes.
		if _, sErr := f.Seek(st.Size()-maxBytes, io.SeekStart); sErr == nil {
			seeked = true
			truncatedPrefix = fmt.Sprintf("...(earlier %d bytes omitted; showing latest %d bytes)\n", st.Size()-maxBytes, maxBytes)
		}
		r = io.LimitReader(f, maxBytes)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	text := string(raw)
	// When seeking into the middle of a large file, drop the truncated partial first line so we
	// never split a multi-byte UTF-8 rune or leave the trailing half of a secret unredacted!
	if seeked {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 && nl+1 < len(text) {
			text = text[nl+1:]
		}
	}
	return truncatedPrefix + redactor.redactText(text), nil
}

func tailLines(lines []string, limit int) string {
	if len(lines) == 0 {
		return ""
	}
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return strings.Join(lines, "\n")
}

func (s *Service) feedbackAPIURL() string {
	s.updateMu.Lock()
	base := strings.TrimRight(strings.TrimSpace(s.feedbackAPIBase), "/")
	s.updateMu.Unlock()
	if base == "" {
		return feedbackDefaultAPIBase
	}
	return base
}

func (s *Service) feedbackClient() *http.Client {
	s.updateMu.Lock()
	c := s.feedbackHTTPClient
	s.updateMu.Unlock()
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (s *Service) submitFeedbackViaGitHubAPI(token string, req FeedbackSubmissionRequest, bundle *feedbackBundleStats) (issueURL, gistURL, gistWarning string, err error) {
	apiBase := s.feedbackAPIURL()
	client := s.feedbackClient()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Step 1: Only upload a GitHub Secret Gist when explicitly opted in by the user (§1 / REQ-11).
	if req.IncludeAllLogs && req.UploadGist && len(bundle.GistFiles) > 0 {
		filesPayload := make(map[string]map[string]string, len(bundle.GistFiles))
		for name, content := range bundle.GistFiles {
			if strings.TrimSpace(content) == "" {
				continue
			}
			filesPayload[name] = map[string]string{"content": content}
		}
		gistReqBody, _ := json.Marshal(map[string]any{
			"description": fmt.Sprintf("OmniForge %s 诊断与用户操作日志 - %s", AppVersion, req.Title),
			"public":      false,
			"files":       filesPayload,
		})
		gReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/gists", bytes.NewReader(gistReqBody))
		if rErr == nil {
			gReq.Header.Set("Authorization", "Bearer "+token)
			gReq.Header.Set("Accept", "application/vnd.github+json")
			gReq.Header.Set("Content-Type", "application/json")
			gReq.Header.Set("User-Agent", "OmniForge/"+AppVersion)
			gResp, gErr := client.Do(gReq)
			if gErr != nil {
				gistWarning = "上传全量日志 Gist 失败（网络错误），已改为将摘要附在 Issue 正文中。"
			} else {
				var gData struct {
					HTMLURL string `json:"html_url"`
					Message string `json:"message"`
				}
				_ = json.NewDecoder(io.LimitReader(gResp.Body, 1<<20)).Decode(&gData)
				_ = gResp.Body.Close()
				if gResp.StatusCode >= 200 && gResp.StatusCode < 300 && gData.HTMLURL != "" {
					gistURL = gData.HTMLURL
				} else {
					gistWarning = fmt.Sprintf("当前 Token 未授权 Gist 上传（HTTP %d），已将关键操作与异常日志附在 Issue 正文中；本地全量 ZIP 已保留。", gResp.StatusCode)
				}
			}
		}
	}

	// Step 2: Create the GitHub Issue on asny374/OmniForge.
	var bodyBuilder strings.Builder
	bodyBuilder.WriteString(truncateRunesWithNote(bundle.ReportMarkdown, 45000, "\n\n...(日志摘要已截断，完整日志见下方链接)"))
	if gistURL != "" {
		fmt.Fprintf(&bodyBuilder, "\n\n---\n### 完整程序与用户操作日志（Secret Gist）\n%s\n", gistURL)
	}
	label := "bug"
	if req.Kind == "suggestion" {
		label = "enhancement"
	}

	issuePayload, _ := json.Marshal(map[string]any{
		"title":  formatFeedbackTitle(req.Kind, req.Title),
		"body":   bodyBuilder.String(),
		"labels": []string{label},
	})
	iReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/repos/"+FeedbackGitHubRepo+"/issues", bytes.NewReader(issuePayload))
	if err != nil {
		return "", gistURL, gistWarning, apperr.Wrap(apperr.CodeInternalError, "构造 GitHub Issue 请求失败。", "", err)
	}
	iReq.Header.Set("Authorization", "Bearer "+token)
	iReq.Header.Set("Accept", "application/vnd.github+json")
	iReq.Header.Set("Content-Type", "application/json")
	iReq.Header.Set("User-Agent", "OmniForge/"+AppVersion)

	iResp, err := client.Do(iReq)
	if err != nil {
		return "", gistURL, gistWarning, apperr.Wrap(apperr.CodeBlocked, "连接 GitHub API 失败，请检查网络连接或改用浏览器预填提交。", "", err)
	}
	defer iResp.Body.Close()

	var iData struct {
		HTMLURL string `json:"html_url"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(iResp.Body, 1<<20)).Decode(&iData)
	if iResp.StatusCode < 200 || iResp.StatusCode >= 300 || iData.HTMLURL == "" {
		return "", gistURL, gistWarning, apperr.New(
			apperr.CodeBlocked,
			fmt.Sprintf("GitHub API 创建 Issue 失败（HTTP %d：%s），请检查 Token 是否具备 public_repo / issues 写入权限。", iResp.StatusCode, strings.TrimSpace(iData.Message)),
			fmt.Sprintf("status=%d", iResp.StatusCode),
		)
	}
	return iData.HTMLURL, gistURL, gistWarning, nil
}

func (s *Service) submitFeedbackViaSMTP(cfg FeedbackSMTPConfig, req FeedbackSubmissionRequest, bundle *feedbackBundleStats) error {
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.FromAddress = strings.TrimSpace(cfg.FromAddress)
	if cfg.Host == "" {
		return apperr.New(apperr.CodeInvalidPath, "请填写 SMTP 服务器地址（如 smtp.gmail.com 或 smtp.qq.com）。", "empty smtp host")
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		if cfg.UseTLS {
			cfg.Port = 465
		} else {
			cfg.Port = 587
		}
	}
	if cfg.Username == "" || strings.TrimSpace(cfg.Password) == "" {
		return apperr.New(apperr.CodeInvalidPath, "请填写发件邮箱账号和应用专用密码 / 授权码。", "empty smtp credentials")
	}
	if cfg.FromAddress == "" {
		cfg.FromAddress = cfg.Username
	}
	if strings.ContainsAny(cfg.FromAddress, "\r\n") || strings.ContainsAny(req.Title, "\r\n") {
		return apperr.New(apperr.CodeInvalidPath, "发件邮箱或标题包含非法换行符。", "header injection guard")
	}

	var attachmentBytes []byte
	var attachmentName string
	if req.IncludeAllLogs && bundle.ZipPath != "" {
		raw, err := os.ReadFile(bundle.ZipPath)
		if err != nil {
			return apperr.Wrap(apperr.CodeLogPersistFailed, "读取反馈日志压缩包附件失败，已中止发送，避免遗漏日志附件。", bundle.ZipPath, err)
		}
		if int64(len(raw)) > feedbackMaxSMTPAttachmentBytes {
			return apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("全量日志压缩包体积（%.1f MiB）超过邮件附件安全上限（20 MiB），请先清理旧日志或使用浏览器/网盘方式附带：%s", float64(len(raw))/(1024*1024), bundle.ZipPath),
				fmt.Sprintf("size=%d", len(raw)),
			)
		}
		attachmentBytes = raw
		attachmentName = filepath.Base(bundle.ZipPath)
	}

	rawMsg := buildFeedbackMIMEEmail(cfg.FromAddress, FeedbackDeveloperEmail, formatFeedbackTitle(req.Kind, req.Title), bundle.ReportMarkdown, attachmentName, attachmentBytes)

	s.updateMu.Lock()
	customSender := s.feedbackSMTPSender
	s.updateMu.Unlock()
	if customSender != nil {
		return customSender(cfg, FeedbackDeveloperEmail, rawMsg)
	}
	return sendSMTPSecure(cfg, FeedbackDeveloperEmail, rawMsg)
}

func buildFeedbackMIMEEmail(from, to, subject, body, attachmentName string, attachmentData []byte) []byte {
	boundary := fmt.Sprintf("OmniForgeFeedbackBoundary_%d", time.Now().UnixNano())
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", to)
	fmt.Fprintf(&buf, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", boundary)

	// Text part
	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	fmt.Fprintf(&buf, "Content-Type: text/plain; charset=\"utf-8\"\r\n")
	fmt.Fprintf(&buf, "Content-Transfer-Encoding: base64\r\n\r\n")
	writeBase64Lines(&buf, []byte(body))
	fmt.Fprintf(&buf, "\r\n")

	// Optional ZIP attachment part
	if attachmentName != "" && len(attachmentData) > 0 {
		fmt.Fprintf(&buf, "--%s\r\n", boundary)
		fmt.Fprintf(&buf, "Content-Type: application/zip; name=%q\r\n", attachmentName)
		fmt.Fprintf(&buf, "Content-Disposition: attachment; filename=%q\r\n", attachmentName)
		fmt.Fprintf(&buf, "Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Lines(&buf, attachmentData)
		fmt.Fprintf(&buf, "\r\n")
	}

	fmt.Fprintf(&buf, "--%s--\r\n", boundary)
	return buf.Bytes()
}

func writeBase64Lines(w *bytes.Buffer, data []byte) {
	encoded := base64.StdEncoding.EncodeToString(data)
	for i := 0; i < len(encoded); i += 76 {
		end := i + 76
		if end > len(encoded) {
			end = len(encoded)
		}
		w.WriteString(encoded[i:end])
		w.WriteString("\r\n")
	}
}

func tailUTF8Safe(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func sendSMTPSecure(cfg FeedbackSMTPConfig, to string, rawMsg []byte) error {
	timeout := feedbackSMTPSessionTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))
	tlsCfg := &tls.Config{
		ServerName: cfg.Host,
		MinVersion: tls.VersionTLS12,
	}

	dialTimeout := min(20*time.Second, timeout)
	var rawConn net.Conn
	if cfg.UseTLS || cfg.Port == 465 {
		dialer := &net.Dialer{Timeout: dialTimeout}
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		if err != nil {
			return apperr.Wrap(apperr.CodeBlocked, "连接 SMTP 服务器失败（TLS），请检查主机、端口和网络。", addr, err)
		}
		rawConn = conn
	} else {
		conn, err := net.DialTimeout("tcp", addr, dialTimeout)
		if err != nil {
			return apperr.Wrap(apperr.CodeBlocked, "连接 SMTP 服务器失败，请检查主机、端口和网络。", addr, err)
		}
		rawConn = conn
	}

	deadline, _ := ctx.Deadline()
	_ = rawConn.SetDeadline(deadline)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = rawConn.SetDeadline(time.Now())
			_ = rawConn.Close()
		case <-done:
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runSMTPSession(rawConn, cfg, addr, tlsCfg, to, rawMsg)
	}()

	select {
	case err := <-errCh:
		if err != nil && ctx.Err() != nil {
			return apperr.Wrap(apperr.CodeBlocked, fmt.Sprintf("SMTP 邮件发送超时（超过 %d 秒无响应），请检查服务器端口、TLS 选项或网络代理。", int(timeout.Seconds())), addr, ctx.Err())
		}
		return err
	case <-ctx.Done():
		_ = rawConn.SetDeadline(time.Now())
		_ = rawConn.Close()
		return apperr.Wrap(apperr.CodeBlocked, fmt.Sprintf("SMTP 邮件发送超时（超过 %d 秒无响应），请检查服务器端口、TLS 选项或网络代理。", int(timeout.Seconds())), addr, ctx.Err())
	}
}

func runSMTPSession(conn net.Conn, cfg FeedbackSMTPConfig, addr string, tlsCfg *tls.Config, to string, rawMsg []byte) error {
	defer func() {
		_ = conn.Close()
	}()

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "初始化 SMTP 会话失败（服务器未返回有效欢迎响应）。", addr, err)
	}
	defer func() {
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		_ = client.Quit()
		_ = client.Close()
	}()

	if !(cfg.UseTLS || cfg.Port == 465) {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return apperr.Wrap(apperr.CodeBlocked, "SMTP STARTTLS 加密握手失败。", addr, err)
			}
		}
	}

	auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	if err := client.Auth(auth); err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "SMTP 认证失败，请核对邮箱账号与应用专用密码 / 授权码。", addr, err)
	}
	if err := client.Mail(cfg.FromAddress); err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "SMTP 发件人被服务器拒绝。", cfg.FromAddress, err)
	}
	if err := client.Rcpt(to); err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "SMTP 收件人被服务器拒绝。", to, err)
	}
	wc, err := client.Data()
	if err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "SMTP 发送邮件正文失败。", addr, err)
	}
	if _, err := wc.Write(rawMsg); err != nil {
		_ = wc.Close()
		return apperr.Wrap(apperr.CodeBlocked, "写入 SMTP 邮件数据失败。", addr, err)
	}
	if err := wc.Close(); err != nil {
		return apperr.Wrap(apperr.CodeBlocked, "提交 SMTP 邮件失败。", addr, err)
	}
	return nil
}
