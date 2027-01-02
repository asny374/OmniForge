package porting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// StructuredReleaseNotes defines the fixed professional release note schema (REQ-09).
type StructuredReleaseNotes struct {
	DonorVersion   string            `json:"donorVersion"`
	TargetVersion  string            `json:"targetVersion"`
	BaseVersion    string            `json:"baseVersion"`
	FlashCommands  []string          `json:"flashCommands"`
	WipeData       string            `json:"wipeData"`      // required | optional | not_required | ""
	SELinuxStatus  string            `json:"selinuxStatus"` // enforcing | permissive | unknown
	KnownIssues    []string          `json:"knownIssues"`
	WontFix        []string          `json:"wontFix"`
	RollbackSteps  []string          `json:"rollbackSteps"`
	Changelog      []string          `json:"changelog"`
	ArtifactSHA256 map[string]string `json:"artifactSha256"`
}

// ReleaseNotesAuditItem describes one missing or filled field in the non-blocking pre-export checklist.
type ReleaseNotesAuditItem struct {
	Field        string `json:"field"`
	Label        string `json:"label"`
	Status       string `json:"status"` // ok | missing
	JumpCardType string `json:"jumpCardType,omitempty"`
}

// ReleaseNotesAudit is a non-blocking pre-export audit summary (REQ-09: never blocks export).
type ReleaseNotesAudit struct {
	Complete     bool                    `json:"complete"`
	MissingCount int                     `json:"missingCount"`
	Items        []ReleaseNotesAuditItem `json:"items"`
}

// ReleaseNotesExportBundle carries rendered Markdown, JSON, and non-blocking pre-export audit.
type ReleaseNotesExportBundle struct {
	Notes    StructuredReleaseNotes `json:"notes"`
	Audit    ReleaseNotesAudit      `json:"audit"`
	Markdown string                 `json:"markdown"`
	JSON     string                 `json:"json"`
}

var (
	winQuotedPathRe  = regexp.MustCompile(`"([A-Za-z]:[\\/][^"\r\n]+)"`)
	uncQuotedPathRe  = regexp.MustCompile(`"(\\\\[^\\"\r\n]+\\[^"\r\n]+)"`)
	unixQuotedPathRe = regexp.MustCompile(`"(/(?:Users|home|Volumes|mnt|tmp|var|opt)/[^"\r\n]+)"`)
	winAbsPathRe     = regexp.MustCompile(`[A-Za-z]:[\\/][^\s"'` + "`" + `]+`)
	uncAbsPathRe     = regexp.MustCompile(`\\\\[^\\\s"'` + "`" + `]+\\[^\s"'` + "`" + `]+`)
	unixAbsPathRe    = regexp.MustCompile(`/(?:Users|home|Volumes|mnt|tmp|var|opt)/[^\s"'` + "`" + `]+`)
)

func baseNameFromAnyPath(p string) string {
	norm := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	if norm == "" {
		return ""
	}
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		return norm[idx+1:]
	}
	return norm
}

// StripLocalPaths removes local filesystem paths (Windows C:\ / C:/, UNC \\host\share,
// Unix/macOS /Users /home /Volumes /mnt /tmp /var /opt, including quoted paths with spaces)
// from free-form lines so exported notes/recipes stay portable.
func StripLocalPaths(s string) string {
	out := winQuotedPathRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.Trim(m, `"`)
		return `"` + baseNameFromAnyPath(inner) + `"`
	})
	out = uncQuotedPathRe.ReplaceAllStringFunc(out, func(m string) string {
		inner := strings.Trim(m, `"`)
		return `"` + baseNameFromAnyPath(inner) + `"`
	})
	out = unixQuotedPathRe.ReplaceAllStringFunc(out, func(m string) string {
		inner := strings.Trim(m, `"`)
		return `"` + baseNameFromAnyPath(inner) + `"`
	})
	out = uncAbsPathRe.ReplaceAllStringFunc(out, func(m string) string {
		return baseNameFromAnyPath(m)
	})
	out = winAbsPathRe.ReplaceAllStringFunc(out, func(m string) string {
		return baseNameFromAnyPath(m)
	})
	out = unixAbsPathRe.ReplaceAllStringFunc(out, func(m string) string {
		return baseNameFromAnyPath(m)
	})
	return out
}

// AutofillStructuredReleaseNotes derives available fields from a porting board, optional compat preflight,
// and optional output artifact directory without requiring manual entry for everything (REQ-09).
func AutofillStructuredReleaseNotes(board Board, compat *CompatPreflightReport, outputDir string) StructuredReleaseNotes {
	notes := StructuredReleaseNotes{
		DonorVersion:   strings.TrimSpace(board.DonorModel),
		TargetVersion:  strings.TrimSpace(board.TargetModel),
		SELinuxStatus:  "unknown",
		FlashCommands:  []string{},
		KnownIssues:    []string{},
		WontFix:        []string{},
		RollbackSteps:  []string{},
		Changelog:      append([]string(nil), board.ChangeLog...),
		ArtifactSHA256: map[string]string{},
	}

	if compat != nil {
		if compat.Donor != nil {
			parts := compactNonEmpty(compat.Donor.Model, compat.Donor.AndroidRelease, compat.Donor.Incremental)
			if len(parts) > 0 {
				notes.DonorVersion = strings.Join(parts, " · ")
			}
		}
		if compat.Base != nil {
			parts := compactNonEmpty(compat.Base.Model, compat.Base.AndroidRelease, compat.Base.Incremental)
			if len(parts) > 0 {
				notes.BaseVersion = strings.Join(parts, " · ")
				if notes.TargetVersion == "" {
					notes.TargetVersion = compat.Base.Model
				}
			}
		}
	}

	for _, c := range board.Cards {
		if !c.Enabled || c.Config == nil {
			continue
		}
		switch c.Type {
		case CardInputDonor:
			if notes.DonorVersion == "" {
				notes.DonorVersion = strings.TrimSpace(stringFromMap(c.Config, "version"))
			}
		case CardInputBase:
			if notes.BaseVersion == "" {
				notes.BaseVersion = strings.TrimSpace(stringFromMap(c.Config, "version"))
			}
		case CardModifySELinux:
			if perm, ok := c.Config["permissive"].(bool); ok {
				if perm {
					notes.SELinuxStatus = "permissive"
				} else {
					notes.SELinuxStatus = "enforcing"
				}
			}
		case CardOutputReleaseNotes:
			if v := strings.TrimSpace(stringFromMap(c.Config, "donorVersion")); v != "" {
				notes.DonorVersion = v
			} else if v := strings.TrimSpace(stringFromMap(c.Config, "donorModel")); v != "" {
				notes.DonorVersion = v
			}
			if v := strings.TrimSpace(stringFromMap(c.Config, "targetVersion")); v != "" {
				notes.TargetVersion = v
			} else if v := strings.TrimSpace(stringFromMap(c.Config, "targetModel")); v != "" {
				notes.TargetVersion = v
			}
			if v := strings.TrimSpace(stringFromMap(c.Config, "baseVersion")); v != "" {
				notes.BaseVersion = v
			} else if v := strings.TrimSpace(stringFromMap(c.Config, "requiredBaseVersion")); v != "" {
				notes.BaseVersion = v
			}
			if v := strings.TrimSpace(stringFromMap(c.Config, "wipeData")); v != "" {
				notes.WipeData = v
			}
			selRaw := strings.ToLower(strings.TrimSpace(stringFromMap(c.Config, "selinuxStatus")))
			if selRaw == "" {
				selRaw = strings.ToLower(strings.TrimSpace(stringFromMap(c.Config, "selinuxMode")))
			}
			if selRaw == "enforcing" || selRaw == "permissive" || selRaw == "unknown" {
				notes.SELinuxStatus = selRaw
			}
			if arr := extractStringSlice(c.Config["flashCommands"]); len(arr) > 0 {
				notes.FlashCommands = arr
			} else if arr := extractStringSlice(c.Config["flashSteps"]); len(arr) > 0 {
				notes.FlashCommands = arr
			}
			if arr := extractStringSlice(c.Config["knownIssues"]); len(arr) > 0 {
				notes.KnownIssues = arr
			}
			if arr := extractStringSlice(c.Config["wontFix"]); len(arr) > 0 {
				notes.WontFix = arr
			}
			if arr := extractStringSlice(c.Config["rollbackSteps"]); len(arr) > 0 {
				notes.RollbackSteps = arr
			} else if arr := extractStringSlice(c.Config["rollbackNote"]); len(arr) > 0 {
				notes.RollbackSteps = arr
			}
			if arr := extractStringSlice(c.Config["changelog"]); len(arr) > 0 {
				notes.Changelog = arr
			}
		}
	}

	if dir := strings.TrimSpace(outputDir); dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			const maxArtifactHashBytes = 2 << 30 // 2 GiB per artifact cap in interactive autofill
			const maxTotalHashBytes = 4 << 30    // 4 GiB total budget to keep UI responsive
			var hashedTotal int64
			for _, ent := range entries {
				if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
					continue
				}
				low := strings.ToLower(ent.Name())
				if !strings.HasSuffix(low, ".img") && !strings.HasSuffix(low, ".zip") && !strings.HasSuffix(low, ".tgz") {
					continue
				}
				full := filepath.Join(dir, ent.Name())
				st, sErr := os.Lstat(full)
				if sErr != nil || !st.Mode().IsRegular() || st.Size() > maxArtifactHashBytes || hashedTotal+st.Size() > maxTotalHashBytes {
					continue
				}
				if sum, hErr := hashSingleArtifact(full); hErr == nil {
					notes.ArtifactSHA256[ent.Name()] = sum
					hashedTotal += st.Size()
				}
			}
		}
	}

	return SanitizeReleaseNotes(notes)
}

func hashSingleArtifact(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SanitizeReleaseNotes normalizes values and strips any local machine paths from all fields (REQ-09).
func SanitizeReleaseNotes(in StructuredReleaseNotes) StructuredReleaseNotes {
	out := StructuredReleaseNotes{
		DonorVersion:   StripLocalPaths(strings.TrimSpace(in.DonorVersion)),
		TargetVersion:  StripLocalPaths(strings.TrimSpace(in.TargetVersion)),
		BaseVersion:    StripLocalPaths(strings.TrimSpace(in.BaseVersion)),
		FlashCommands:  sanitizeLines(in.FlashCommands),
		WipeData:       strings.TrimSpace(in.WipeData),
		SELinuxStatus:  strings.ToLower(strings.TrimSpace(in.SELinuxStatus)),
		KnownIssues:    sanitizeLines(in.KnownIssues),
		WontFix:        sanitizeLines(in.WontFix),
		RollbackSteps:  sanitizeLines(in.RollbackSteps),
		Changelog:      sanitizeLines(in.Changelog),
		ArtifactSHA256: map[string]string{},
	}
	if out.SELinuxStatus != "enforcing" && out.SELinuxStatus != "permissive" {
		out.SELinuxStatus = "unknown"
	}
	for k, v := range in.ArtifactSHA256 {
		base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(k), `\`, "/"))
		val := strings.TrimSpace(v)
		if base != "" && base != "." && val != "" {
			out.ArtifactSHA256[base] = val
		}
	}
	return out
}

func sanitizeLines(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		clean := StripLocalPaths(strings.TrimSpace(s))
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

// AuditStructuredReleaseNotes inspects all required release fields without blocking export (REQ-09).
func AuditStructuredReleaseNotes(notes StructuredReleaseNotes) ReleaseNotesAudit {
	items := []ReleaseNotesAuditItem{
		checkNoteField("donorVersion", "供体版本", notes.DonorVersion != "", string(CardInputDonor)),
		checkNoteField("targetVersion", "目标机型/版本", notes.TargetVersion != "", string(CardInputBase)),
		checkNoteField("baseVersion", "底包版本", notes.BaseVersion != "", string(CardInputBase)),
		checkNoteField("flashCommands", "刷法命令", len(notes.FlashCommands) > 0, string(CardOutputReleaseNotes)),
		checkNoteField("wipeData", "是否清数据", notes.WipeData != "", string(CardOutputReleaseNotes)),
		checkNoteField("selinuxStatus", "SELinux 状态", notes.SELinuxStatus == "enforcing" || notes.SELinuxStatus == "permissive", string(CardModifySELinux)),
		checkNoteField("knownIssues", "已知问题", len(notes.KnownIssues) > 0, string(CardOutputReleaseNotes)),
		checkNoteField("rollbackSteps", "回退/救砖方法", len(notes.RollbackSteps) > 0, string(CardOutputReleaseNotes)),
		checkNoteField("changelog", "更新记录", len(notes.Changelog) > 0, string(CardOutputReleaseNotes)),
		checkNoteField("artifactSha256", "产物 SHA-256", len(notes.ArtifactSHA256) > 0, string(CardOutputSuper)),
	}
	missing := 0
	for _, it := range items {
		if it.Status == "missing" {
			missing++
		}
	}
	return ReleaseNotesAudit{
		Complete:     missing == 0,
		MissingCount: missing,
		Items:        items,
	}
}

func checkNoteField(field, label string, filled bool, jumpCardType string) ReleaseNotesAuditItem {
	st := "missing"
	if filled {
		st = "ok"
	}
	return ReleaseNotesAuditItem{
		Field:        field,
		Label:        label,
		Status:       st,
		JumpCardType: jumpCardType,
	}
}

// ExportStructuredReleaseNotes generates Markdown + JSON + non-blocking pre-export checklist (REQ-09).
func ExportStructuredReleaseNotes(notes StructuredReleaseNotes) ReleaseNotesExportBundle {
	clean := SanitizeReleaseNotes(notes)
	audit := AuditStructuredReleaseNotes(clean)

	valOrMissing := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return "[缺失]"
		}
		return v
	}

	var sb strings.Builder
	sb.WriteString("# Release Notes\n\n")
	sb.WriteString("## 版本信息\n")
	sb.WriteString(fmt.Sprintf("- **供体版本**：%s\n", valOrMissing(clean.DonorVersion)))
	sb.WriteString(fmt.Sprintf("- **目标版本**：%s\n", valOrMissing(clean.TargetVersion)))
	sb.WriteString(fmt.Sprintf("- **底包版本**：%s\n", valOrMissing(clean.BaseVersion)))
	sb.WriteString(fmt.Sprintf("- **是否清数据**：%s\n", valOrMissing(clean.WipeData)))
	sb.WriteString(fmt.Sprintf("- **SELinux 状态**：`%s`\n\n", clean.SELinuxStatus))

	sb.WriteString("## 刷法命令\n")
	if len(clean.FlashCommands) > 0 {
		sb.WriteString("```bash\n")
		for _, cmd := range clean.FlashCommands {
			sb.WriteString(cmd + "\n")
		}
		sb.WriteString("```\n\n")
	} else {
		sb.WriteString("- [缺失]\n\n")
	}

	writeBulletSection(&sb, "已知问题", clean.KnownIssues)
	writeBulletSection(&sb, "不修项", clean.WontFix)
	writeBulletSection(&sb, "回退 / 救砖方法", clean.RollbackSteps)
	writeBulletSection(&sb, "更新记录", clean.Changelog)

	sb.WriteString("## 产物 SHA-256\n")
	if len(clean.ArtifactSHA256) > 0 {
		keys := make([]string, 0, len(clean.ArtifactSHA256))
		for k := range clean.ArtifactSHA256 {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteString(fmt.Sprintf("- `%s`: `%s`\n", k, clean.ArtifactSHA256[k]))
		}
	} else {
		sb.WriteString("- [缺失]\n")
	}

	jsonBytes, _ := json.MarshalIndent(clean, "", "  ")
	return ReleaseNotesExportBundle{
		Notes:    clean,
		Audit:    audit,
		Markdown: sb.String(),
		JSON:     string(jsonBytes),
	}
}

func writeBulletSection(sb *strings.Builder, title string, items []string) {
	sb.WriteString("## " + title + "\n")
	if len(items) == 0 {
		sb.WriteString("- [缺失]\n\n")
		return
	}
	for _, it := range items {
		sb.WriteString("- " + it + "\n")
	}
	sb.WriteString("\n")
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, el := range v {
			if s := strings.TrimSpace(fmt.Sprint(el)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		lines := strings.Split(strings.ReplaceAll(v, "\r\n", "\n"), "\n")
		out := make([]string, 0, len(lines))
		for _, l := range lines {
			if s := strings.TrimSpace(l); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func compactNonEmpty(vals ...string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}
