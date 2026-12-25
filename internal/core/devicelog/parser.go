package devicelog

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"omniforge/internal/core/applog"
)

// ParsedLine represents one parsed Android logcat line with crash & boot-stage annotations.
type ParsedLine struct {
	ID          uint64 `json:"id"`
	Timestamp   string `json:"timestamp"`
	PID         string `json:"pid,omitempty"`
	TID         string `json:"tid,omitempty"`
	LogcatLevel string `json:"logcatLevel"` // V | D | I | W | E | F
	ViewerLevel string `json:"viewerLevel"` // DEBUG | INFO | WARN | ERROR
	Tag         string `json:"tag"`
	Message     string `json:"message"`
	Raw         string `json:"raw"`
	IsCrash     bool   `json:"isCrash,omitempty"`
	CrashKind   string `json:"crashKind,omitempty"`
	IsBootEvent bool   `json:"isBootEvent,omitempty"`
}

// CrashMarker represents a top-pinned detected crash/panic/bootloop/AVB/SELinux critical event.
type CrashMarker struct {
	LineID    uint64 `json:"lineId"`
	Timestamp string `json:"timestamp"`
	Kind      string `json:"kind"` // FATAL_EXCEPTION | NATIVE_CRASH | KERNEL_PANIC | BOOTLOOP | AVB_VERITY | SELINUX_DENIAL | WATCHDOG_ANR
	Tag       string `json:"tag"`
	Summary   string `json:"summary"`
}

// BootFailureSegment represents an automatically bracketed boot-stage failure paragraph (Spec Section 5).
type BootFailureSegment struct {
	Title       string   `json:"title"`
	StartLineID uint64   `json:"startLineId"`
	EndLineID   uint64   `json:"endLineId"`
	Reason      string   `json:"reason"`
	Lines       []string `json:"lines"`
}

// LogAnalysis summarizes crash markers and boot-stage diagnostics over a set of device logs.
type LogAnalysis struct {
	TotalLines          int                  `json:"totalLines"`
	CrashCount          int                  `json:"crashCount"`
	BootCompleted       bool                 `json:"bootCompleted"`
	BootMilestones      []string             `json:"bootMilestones"`
	Crashes             []CrashMarker        `json:"crashes"`
	BootFailureSegments []BootFailureSegment `json:"bootFailureSegments"`
}

// Standard Android `logcat -v threadtime`:
// `12-15 19:30:01.123  1234  5678 E AndroidRuntime: FATAL EXCEPTION: main`
var threadtimeRe = regexp.MustCompile(`^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3})\s+(\d+)\s+(\d+)\s+([VDIWEFA])\s+([^:]+?)\s*:\s?(.*)$`)

// Standard Android `logcat -v brief`:
// `E/AndroidRuntime( 1234): FATAL EXCEPTION: main`
var briefRe = regexp.MustCompile(`^([VDIWEFA])/([^(]+?)\(\s*(\d+)\):\s?(.*)$`)

// ParseLogcatLine parses a single raw logcat line and classifies crash/boot signals.
func ParseLogcatLine(id uint64, raw string) ParsedLine {
	trimmed := strings.TrimRight(raw, "\r\n")
	pl := ParsedLine{
		ID:          id,
		Timestamp:   time.Now().Format("15:04:05.000"),
		LogcatLevel: "I",
		ViewerLevel: string(applog.LevelInfo),
		Tag:         "logcat",
		Message:     trimmed,
		Raw:         trimmed,
	}

	if m := threadtimeRe.FindStringSubmatch(trimmed); len(m) == 7 {
		pl.Timestamp = m[1]
		pl.PID = m[2]
		pl.TID = m[3]
		pl.LogcatLevel = m[4]
		pl.Tag = strings.TrimSpace(m[5])
		pl.Message = m[6]
	} else if m := briefRe.FindStringSubmatch(trimmed); len(m) == 5 {
		pl.LogcatLevel = m[1]
		pl.Tag = strings.TrimSpace(m[2])
		pl.PID = m[3]
		pl.Message = m[4]
	}

	switch pl.LogcatLevel {
	case "V", "D":
		pl.ViewerLevel = string(applog.LevelDebug)
	case "I":
		pl.ViewerLevel = string(applog.LevelInfo)
	case "W":
		pl.ViewerLevel = string(applog.LevelWarn)
	case "E", "F", "A":
		pl.ViewerLevel = string(applog.LevelError)
	}

	pl.CrashKind = detectCrashKind(pl.LogcatLevel, pl.Tag, pl.Message)
	pl.IsCrash = pl.CrashKind != ""
	pl.IsBootEvent = detectBootEvent(pl.Tag, pl.Message)
	return pl
}

// ToViewerEntry converts a ParsedLine into the shared applog.Entry consumed by ReusableLogViewer
// so Device Logs and Application Logs share the exact same viewer component (Spec Section 7).
func (p ParsedLine) ToViewerEntry() applog.Entry {
	tag := p.Tag
	if p.PID != "" {
		tag = fmt.Sprintf("%s[%s/%s]", p.Tag, p.LogcatLevel, p.PID)
	}
	code := ""
	if p.IsCrash {
		code = p.CrashKind
	}
	return applog.Entry{
		ID:        p.ID,
		Timestamp: p.Timestamp,
		Level:     applog.Level(p.ViewerLevel),
		Tag:       tag,
		ErrorCode: code,
		Message:   p.Message,
		Detail:    p.Raw,
		Source:    "device",
	}
}

func detectCrashKind(lvl, tag, msg string) string {
	lowTag := strings.ToLower(tag)
	lowMsg := strings.ToLower(msg)
	if strings.Contains(lowMsg, "kernel panic") || strings.Contains(lowMsg, "bug: unable to handle kernel") {
		return "KERNEL_PANIC"
	}
	if strings.Contains(lowMsg, "fatal exception") || (lowTag == "androidruntime" && strings.Contains(lowMsg, "shutting down vm")) {
		return "FATAL_EXCEPTION"
	}
	if strings.Contains(lowMsg, "fatal signal") || lowTag == "debug" && strings.Contains(lowMsg, "backtrace:") || strings.Contains(lowMsg, "tombstone written") {
		return "NATIVE_CRASH"
	}
	if (strings.Contains(lowTag, "avb_slot_verify") || strings.Contains(lowMsg, "avb_slot_verify") || strings.Contains(lowMsg, "error_verification") || strings.Contains(lowMsg, "error_rollback_index")) &&
		(strings.Contains(lowMsg, "error") || strings.Contains(lowMsg, "fail")) ||
		(strings.Contains(lowTag, "verity") || strings.Contains(lowMsg, "dm-verity")) && (strings.Contains(lowMsg, "corrupt") || strings.Contains(lowMsg, "error")) {
		return "AVB_VERITY"
	}
	if strings.Contains(lowMsg, "avc: denied") {
		return "SELINUX_DENIAL"
	}
	if strings.Contains(lowMsg, "anr in ") || (lowTag == "watchdog" && (lvl == "E" || lvl == "F" || strings.Contains(lowMsg, "killing"))) {
		return "WATCHDOG_ANR"
	}
	if (lowTag == "init" && strings.Contains(lowMsg, "service 'zygote'") && strings.Contains(lowMsg, "exited")) ||
		(strings.Contains(lowMsg, "bootloop")) ||
		(lowTag == "fs_mgr" && (strings.Contains(lowMsg, "failed to mount") || strings.Contains(lowMsg, "unable to mount"))) {
		return "BOOTLOOP"
	}
	if lvl == "F" {
		return "FATAL"
	}
	return ""
}

func detectBootEvent(tag, msg string) bool {
	lowTag := strings.ToLower(tag)
	lowMsg := strings.ToLower(msg)
	switch lowTag {
	case "init", "fs_mgr", "vold", "apexd", "zygote", "zygote64", "systemserver", "bootanimation", "surfaceflinger":
		return true
	}
	return strings.Contains(lowMsg, "sys.boot_completed") ||
		strings.Contains(lowMsg, "mount_all") ||
		strings.Contains(lowMsg, "avb_slot_verify") ||
		strings.Contains(lowMsg, "failed to mount")
}

// AnalyzeLines performs automatic crash tagging and boot-stage failure paragraph bracketing
// across captured or replayed device log lines (Spec Section 5).
func AnalyzeLines(lines []ParsedLine) LogAnalysis {
	out := LogAnalysis{
		TotalLines:          len(lines),
		BootMilestones:      []string{},
		Crashes:             []CrashMarker{},
		BootFailureSegments: []BootFailureSegment{},
	}

	milestoneSeen := make(map[string]bool)
	addMilestone := func(key, label string) {
		if !milestoneSeen[key] {
			milestoneSeen[key] = true
			out.BootMilestones = append(out.BootMilestones, label)
		}
	}

	zygoteExits := 0
	lastSegmentEnd := -1

	for i, l := range lines {
		lowMsg := strings.ToLower(l.Message)
		lowTag := strings.ToLower(l.Tag)

		// Detect boot-stage milestones
		if strings.Contains(lowMsg, "mount_all") || lowTag == "fs_mgr" {
			addMilestone("fs_mgr", fmt.Sprintf("[%s] 分区挂载阶段 (fs_mgr)", l.Timestamp))
		}
		if strings.Contains(lowTag, "zygote") || strings.Contains(lowMsg, "start zygote") {
			addMilestone("zygote", fmt.Sprintf("[%s] Zygote 启动", l.Timestamp))
		}
		if lowTag == "systemserver" {
			addMilestone("systemserver", fmt.Sprintf("[%s] SystemServer 启动", l.Timestamp))
		}
		if strings.Contains(lowMsg, "sys.boot_completed") && (strings.Contains(lowMsg, "=1") || strings.Contains(lowMsg, "to '1'") || strings.Contains(lowMsg, " 1")) {
			out.BootCompleted = true
			addMilestone("boot_completed", fmt.Sprintf("[%s] sys.boot_completed=1（系统启动完成）", l.Timestamp))
		}

		if strings.Contains(lowMsg, "zygote") && (strings.Contains(lowMsg, "exited") || strings.Contains(lowMsg, "died") || strings.Contains(lowMsg, "restarting")) {
			zygoteExits++
		}

		if l.IsCrash && len(out.Crashes) < 200 {
			out.Crashes = append(out.Crashes, CrashMarker{
				LineID:    l.ID,
				Timestamp: l.Timestamp,
				Kind:      l.CrashKind,
				Tag:       l.Tag,
				Summary:   l.Message,
			})
		}

		// Bracket boot-stage failure segments (context window: 2 lines before .. 5 lines after).
		isBootFailure := l.IsCrash && (l.CrashKind == "BOOTLOOP" || l.CrashKind == "KERNEL_PANIC" || l.CrashKind == "AVB_VERITY" ||
			(l.IsBootEvent && (l.CrashKind == "FATAL_EXCEPTION" || l.CrashKind == "NATIVE_CRASH" || l.CrashKind == "SELINUX_DENIAL")))
		if isBootFailure && i > lastSegmentEnd && len(out.BootFailureSegments) < 30 {
			startIdx := max(0, i-2)
			endIdx := min(len(lines)-1, i+5)
			lastSegmentEnd = endIdx
			segLines := make([]string, 0, endIdx-startIdx+1)
			for j := startIdx; j <= endIdx; j++ {
				segLines = append(segLines, lines[j].Raw)
			}
			out.BootFailureSegments = append(out.BootFailureSegments, BootFailureSegment{
				Title:       fmt.Sprintf("开机异常段落 #%d（%s · %s）", len(out.BootFailureSegments)+1, l.CrashKind, l.Tag),
				StartLineID: lines[startIdx].ID,
				EndLineID:   lines[endIdx].ID,
				Reason:      l.Message,
				Lines:       segLines,
			})
		}
	}

	if zygoteExits >= 2 {
		out.Crashes = append([]CrashMarker{{
			LineID:  lines[0].ID,
			Kind:    "BOOTLOOP",
			Tag:     "boot-analyzer",
			Summary: fmt.Sprintf("检测到 Zygote 进程异常退出/重启 %d 次，疑似卡米/Bootloop！", zygoteExits),
		}}, out.Crashes...)
	}
	out.CrashCount = len(out.Crashes)
	return out
}
