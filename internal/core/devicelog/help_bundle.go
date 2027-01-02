package devicelog

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"omniforge/internal/core/applog"
)

// BootTimelineStage describes one milestone stage and its elapsed delta during Android boot (E5).
type BootTimelineStage struct {
	StageName string `json:"stageName"`
	Timestamp string `json:"timestamp"`
	OffsetMs  int64  `json:"offsetMs"`
	DeltaMs   int64  `json:"deltaMs"`
	LineID    uint64 `json:"lineId"`
}

// AnnotateSELinuxRisk populates RiskLevel and RiskNote on each extracted SELinuxAllowRule (E2).
func AnnotateSELinuxRisk(ext *SELinuxPolicyExtract) {
	if ext == nil {
		return
	}
	for i := range ext.Rules {
		r := &ext.Rules[i]
		src := strings.ToLower(r.SourceContext)
		tgt := strings.ToLower(r.TargetContext)
		cls := strings.ToLower(r.TClass)
		perms := strings.ToLower(strings.Join(r.Permissions, " "))

		switch {
		case tgt == "unlabeled":
			r.RiskLevel = "high"
			r.RiskNote = "目标为 unlabeled（未打标签文件）！切勿盲目 allow，请先修复分区的 file_contexts 标签。"
		case strings.Contains(perms, "execmem") || strings.Contains(perms, "execstack") || strings.Contains(perms, "setenforce"):
			r.RiskLevel = "high"
			r.RiskNote = "涉及敏感内存执行或 SELinux 开关权限，放宽可能触发安全检测或系统不稳定。"
		case tgt == "system_data_file" || tgt == "kernel" || src == "untrusted_app" || (cls == "binder" && strings.Contains(perms, "call")):
			r.RiskLevel = "medium"
			r.RiskNote = "跨敏感域或数据目录访问，请确认确实是移植功能所需再放行。"
		default:
			r.RiskLevel = "low"
			r.RiskNote = "常规硬件/服务访问权限，风险较低。"
		}
	}
}

// AnalyzeBootTimeline computes milestone timestamps and stage deltas from parsed logcat lines (E5).
func AnalyzeBootTimeline(lines []ParsedLine) []BootTimelineStage {
	type milestoneDef struct {
		name  string
		match func(lowTag, lowMsg string) bool
	}
	defs := []milestoneDef{
		{name: "init / 早期挂载", match: func(t, m string) bool { return t == "init" || t == "fs_mgr" }},
		{name: "vold / 存储就绪", match: func(t, m string) bool { return t == "vold" }},
		{name: "Zygote 启动", match: func(t, m string) bool { return strings.Contains(t, "zygote") || strings.Contains(m, "startzygote") }},
		{name: "SurfaceFlinger 显示", match: func(t, m string) bool { return strings.Contains(t, "surfaceflinger") }},
		{name: "SystemServer 核心服务", match: func(t, m string) bool { return strings.Contains(t, "systemserver") || strings.Contains(m, "entered the android system server") }},
		{name: "ActivityManager / 桌面", match: func(t, m string) bool { return t == "activitymanager" && (strings.Contains(m, "boot") || strings.Contains(m, "start proc")) }},
		{name: "Boot Completed (开机完成)", match: func(_, m string) bool { return strings.Contains(m, "sys.boot_completed=1") || strings.Contains(m, "boot_completed") }},
	}

	seen := make(map[string]bool)
	var stages []BootTimelineStage
	var prevRawMs int64 = -1
	var cumOffsetMs int64 = 0

	for i, l := range lines {
		lowTag := strings.ToLower(l.Tag)
		lowMsg := strings.ToLower(l.Message)
		for _, d := range defs {
			if seen[d.name] {
				continue
			}
			if d.match(lowTag, lowMsg) {
				seen[d.name] = true
				ms := parseLogcatTimeMs(l.Timestamp)
				var delta int64
				if ms >= 0 {
					if prevRawMs < 0 {
						prevRawMs = ms
					} else {
						diff := ms - prevRawMs
						// Handle Dec 31 -> Jan 1 year rollover
						if diff < -300*24*3600*1000 {
							diff += 366 * 24 * 3600 * 1000
						}
						// Ignore negative jumps or absurd RTC epoch jumps (> 1 hour between boot stages)
						if diff >= 0 && diff <= 3600*1000 {
							delta = diff
							cumOffsetMs += diff
						}
						prevRawMs = ms
					}
				}
				lineID := l.ID
				if lineID == 0 {
					lineID = uint64(i + 1)
				}
				stages = append(stages, BootTimelineStage{
					StageName: d.name,
					Timestamp: l.Timestamp,
					OffsetMs:  cumOffsetMs,
					DeltaMs:   delta,
					LineID:    lineID,
				})
			}
		}
	}
	return stages
}

func parseLogcatTimeMs(ts string) int64 {
	// Typical logcat threadtime timestamp: "12-28 14:22:01.421", or brief "14:22:01.421"
	ts = strings.TrimSpace(ts)
	if len(ts) < 8 {
		return -1
	}
	if t, err := time.Parse("2006-01-02 15:04:05.000", "2024-"+ts); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse("2006-01-02 15:04:05.000", "2024-01-01 "+ts); err == nil {
		return t.UnixMilli()
	}
	return -1
}

var (
	redactIMEI15Re = regexp.MustCompile(`\b\d{15}\b`)
	redactMACRe    = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}\b`)
	redactWinUser  = regexp.MustCompile(`(?i)([A-Z]:[\\/]Users[\\/])([^\\/\s"']+)`)
	redactUnixUser = regexp.MustCompile(`(/(?:Users|home)/)([^/\s"']+)`)
)

func isValidLuhn15(digits string) bool {
	if len(digits) != 15 {
		return false
	}
	sum := 0
	for i := 0; i < 15; i++ {
		d := int(digits[i] - '0')
		if d < 0 || d > 9 {
			return false
		}
		if i%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// RedactSensitiveLogText strips credentials, IMEI/MEID, MAC, email, IPv4/IPv6, Wi-Fi SSID,
// device serials, and local usernames without corrupting ROM version numbers or timestamps (E1/REQ-11).
func RedactSensitiveLogText(in string) string {
	s, _ := applog.RedactPrivacyData(in)
	s = redactMACRe.ReplaceAllString(s, "[REDACTED_MAC]")
	s = redactIMEI15Re.ReplaceAllStringFunc(s, func(m string) string {
		if isValidLuhn15(m) {
			return "[REDACTED_IMEI]"
		}
		return m
	})
	s = redactWinUser.ReplaceAllString(s, "${1}[REDACTED_USER]")
	s = redactUnixUser.ReplaceAllString(s, "${1}[REDACTED_USER]")
	return s
}

func redactWithSerial(in string, info *DeviceInfo) string {
	s := RedactSensitiveLogText(in)
	if info != nil {
		serial := strings.TrimSpace(info.Serial)
		if len(serial) >= 4 && serial != "未读到" {
			s = strings.ReplaceAll(s, serial, "[REDACTED_SERIAL]")
		}
	}
	return s
}

// BuildRedactedHelpBundleMarkdown creates a single-page privacy-redacted troubleshooting Markdown report
// ready to paste into forums or group chats (E1).
func BuildRedactedHelpBundleMarkdown(info *DeviceInfo, analysis LogAnalysis) string {
	var sb strings.Builder
	sb.WriteString("# OmniForge 脱敏排错求助报告\n\n")
	fmt.Fprintf(&sb, "- 生成时间：%s（已自动脱敏序列号 / IMEI / MAC / IP / 邮箱 / 本机用户名）\n", time.Now().Format("2006-01-02 15:04:05"))
	if info != nil && (info.Brand != "" || info.Model != "") {
		fmt.Fprintf(&sb, "- 设备信息：%s %s（代号 `%s` · Android %s · API %s）\n",
			info.Brand, info.Model, info.DeviceCode, info.AndroidVersion, info.SDKVersion)
		fmt.Fprintf(&sb, "- 安全与架构：BL=`%s` · SELinux=`%s` · 槽位=`%s` · SoC=`%s`\n",
			info.BootloaderState, info.SELinuxMode, info.CurrentSlot, info.SoCModel)
	}
	fmt.Fprintf(&sb, "- 日志统计：共 %d 行 · 崩溃/致命标记 %d 条 · 开机完成标志=%v\n\n",
		analysis.TotalLines, analysis.CrashCount, analysis.BootCompleted)

	if len(analysis.PortingDiagnostics) > 0 {
		sb.WriteString("## 1. 自动识别的高频排错线索\n\n")
		for _, d := range analysis.PortingDiagnostics {
			fmt.Fprintf(&sb, "- **[%s] %s**（命中 %d 次）\n  - 建议：%s\n", strings.ToUpper(d.Severity), d.Title, d.Hits, d.Suggestion)
			if d.SampleLine != "" {
				fmt.Fprintf(&sb, "  - 样本：`%s`\n", redactWithSerial(d.SampleLine, info))
			}
		}
		sb.WriteString("\n")
	}

	if len(analysis.BootTimeline) > 0 {
		sb.WriteString("## 2. 开机阶段耗时瀑布流\n\n| 阶段 | 时间戳 | 累计耗时 | 阶段增量 |\n| --- | --- | --- | --- |\n")
		for _, st := range analysis.BootTimeline {
			fmt.Fprintf(&sb, "| %s | %s | +%d ms | +%d ms |\n", st.StageName, st.Timestamp, st.OffsetMs, st.DeltaMs)
		}
		sb.WriteString("\n")
	}

	if len(analysis.Crashes) > 0 {
		sb.WriteString("## 3. 崩溃 / 致命错误摘录（前 20 条）\n\n")
		limit := min(20, len(analysis.Crashes))
		for i := 0; i < limit; i++ {
			c := analysis.Crashes[i]
			fmt.Fprintf(&sb, "- `#%d` [%s] **%s** `%s`: %s\n", c.LineID, c.Timestamp, c.Kind, c.Tag, redactWithSerial(c.Summary, info))
		}
		sb.WriteString("\n")
	}

	if len(analysis.BootFailureSegments) > 0 {
		sb.WriteString("## 4. 开机异常上下文片段\n\n")
		limit := min(3, len(analysis.BootFailureSegments))
		for i := 0; i < limit; i++ {
			seg := analysis.BootFailureSegments[i]
			fmt.Fprintf(&sb, "### %s (#%d–#%d · %s)\n\n```text\n%s\n```\n\n",
				seg.Title, seg.StartLineID, seg.EndLineID, seg.Reason, redactWithSerial(strings.Join(seg.Lines, "\n"), info))
		}
	}

	if analysis.SELinuxExtract != nil && analysis.SELinuxExtract.UniqueRules > 0 {
		sb.WriteString("## 5. 提取的 SELinux avc: denied 规则\n\n```te\n")
		sb.WriteString(analysis.SELinuxExtract.PolicyText)
		sb.WriteString("```\n")
	}
	return sb.String()
}
