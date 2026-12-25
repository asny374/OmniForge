package rommeta

import (
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// OutputNameVars provides substitution values for Settings.Paths.OutputNameTemplate.
type OutputNameVars struct {
	Model        string `json:"model"`
	Version      string `json:"version"`
	Region       string `json:"region"`
	Format       string `json:"format"`
	Partition    string `json:"partition"`
	FallbackStem string `json:"fallbackStem"`
}

// NameTemplateVariable documents a supported output naming template variable.
type NameTemplateVariable struct {
	Token       string `json:"token"`
	Description string `json:"description"`
}

// OutputNameVariables lists all variables supported by RenderOutputName.
var OutputNameVariables = []NameTemplateVariable{
	{Token: "{model}", Description: "机型代号（识别不到时回退原包名）"},
	{Token: "{version}", Description: "系统版本号（如 V12.5.1.0.QDGCNXM）"},
	{Token: "{region}", Description: "区域代码（如 CN / MI / EU）"},
	{Token: "{date}", Description: "导出日期（YYYYMMDD）"},
	{Token: "{time}", Description: "导出时间（HHMMSS）"},
	{Token: "{datetime}", Description: "日期时间（YYYYMMDD-HHMMSS）"},
	{Token: "{format}", Description: "导出形式（tgz / script / img）"},
	{Token: "{partition}", Description: "分区名（单分区导出时有效）"},
}

// RenderOutputName expands a user-configured naming template (e.g. "{model}_{version}_{date}")
// into a clean, Windows-safe filename stem without file extension.
func RenderOutputName(template string, vars OutputNameVars, now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	tpl := strings.TrimSpace(template)
	if tpl == "" {
		tpl = "{model}_{version}_{date}"
	}
	model := strings.TrimSpace(vars.Model)
	if model == "" {
		model = stripArchiveExts(filepath.Base(strings.TrimSpace(vars.FallbackStem)))
	}
	replacer := strings.NewReplacer(
		"{model}", model,
		"{version}", strings.TrimSpace(vars.Version),
		"{region}", strings.TrimSpace(vars.Region),
		"{date}", now.Format("20060102"),
		"{time}", now.Format("150405"),
		"{datetime}", now.Format("20060102-150405"),
		"{format}", strings.TrimSpace(vars.Format),
		"{partition}", strings.TrimSpace(vars.Partition),
	)
	rendered := sanitizeWindowsStem(replacer.Replace(tpl))
	if rendered == "" {
		rendered = sanitizeWindowsStem(stripArchiveExts(filepath.Base(strings.TrimSpace(vars.FallbackStem))))
	}
	if rendered == "" {
		return "omniforge-output"
	}
	return rendered
}

// RenderPartitionOutputName renders a filename stem for a partition image export.
// When ensurePartitionDistinct is true (e.g., multi-partition export), it guarantees the partition
// name is reflected in the stem even if the template omitted `{partition}`, preventing silent file overwrites.
func RenderPartitionOutputName(template string, vars OutputNameVars, now time.Time, ensurePartitionDistinct bool) string {
	stem := RenderOutputName(template, vars, now)
	part := sanitizeWindowsStem(strings.TrimSpace(vars.Partition))
	if !ensurePartitionDistinct || part == "" {
		return stem
	}
	if strings.Contains(template, "{partition}") && strings.Contains(strings.ToLower(stem), strings.ToLower(part)) {
		return stem
	}
	// Avoid duplicating suffix if the rendered stem already ends with the partition token.
	lowStem := strings.ToLower(stem)
	lowPart := strings.ToLower(part)
	if lowStem == lowPart || strings.HasSuffix(lowStem, "_"+lowPart) || strings.HasSuffix(lowStem, "-"+lowPart) {
		return stem
	}
	return sanitizeWindowsStem(stem + "_" + part)
}

func sanitizeWindowsStem(raw string) string {
	var b strings.Builder
	prevSep := false
	for _, r := range raw {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			if !prevSep && b.Len() > 0 {
				b.WriteByte('_')
				prevSep = true
			}
			continue
		}
		if r == '_' || r == '-' {
			if prevSep {
				continue
			}
			prevSep = true
			b.WriteRune(r)
			continue
		}
		prevSep = false
		b.WriteRune(r)
	}
	clean := strings.Trim(b.String(), " ._-")
	// Limit rune length so full paths stay well below Windows path limits.
	runes := []rune(clean)
	if len(runes) > 100 {
		clean = strings.Trim(string(runes[:100]), " ._-")
	}
	if clean == "" || clean == "." || clean == ".." {
		return ""
	}
	if isWindowsReservedName(clean) {
		clean = "rom_" + clean
	}
	return clean
}

func isWindowsReservedName(name string) bool {
	base := strings.ToUpper(name)
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}
