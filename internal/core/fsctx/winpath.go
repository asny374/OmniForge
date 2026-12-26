package fsctx

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

var winReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// NeedsWindowsEscape reports whether a single POSIX path segment cannot be stored verbatim
// on Windows NTFS (illegal characters, trailing dot/space, or Windows reserved device names).
func NeedsWindowsEscape(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	if strings.TrimRight(seg, " .") != seg {
		return true
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if c < 0x20 || strings.ContainsRune(`<>:"/\|?*`, rune(c)) {
			return true
		}
	}
	stem := seg
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if winReservedNames[strings.ToUpper(stem)] {
		return true
	}
	if !filepath.IsLocal(seg) {
		return true
	}
	return false
}

// HostPathMapper deterministically maps POSIX paths inside an Android image to NTFS-safe
// relative host paths, resolving illegal characters, reserved names, trailing dots/spaces,
// and case-only collisions without silent overwrites.
type HostPathMapper struct {
	usedLowerByDir map[string]map[string]string // parentHostRel -> lower(hostSeg) -> origSeg
	exactByDir     map[string]map[string]string // parentHostRel -> origSeg -> hostSeg
	hostToOrig     map[string]string            // hostRelPosix -> origRelPosix (only when different)
}

// NewHostPathMapper creates an empty HostPathMapper for one partition unpack.
func NewHostPathMapper() *HostPathMapper {
	return &HostPathMapper{
		usedLowerByDir: make(map[string]map[string]string),
		exactByDir:     make(map[string]map[string]string),
		hostToOrig:     make(map[string]string),
	}
}

// Map converts an original POSIX relative path (no leading slash) into an NTFS-safe relative
// POSIX path and records the reversible mapping whenever hostRel != origRel.
func (m *HostPathMapper) Map(origRelPosix string) string {
	cleaned := strings.Trim(origRelPosix, "/")
	if cleaned == "" || cleaned == "." {
		return ""
	}
	parts := strings.Split(cleaned, "/")
	hostParts := make([]string, 0, len(parts))
	parentHost := ""

	for _, seg := range parts {
		if m.exactByDir[parentHost] == nil {
			m.exactByDir[parentHost] = make(map[string]string)
		}
		if m.usedLowerByDir[parentHost] == nil {
			m.usedLowerByDir[parentHost] = make(map[string]string)
		}
		hostSeg, ok := m.exactByDir[parentHost][seg]
		if !ok {
			hostSeg = m.allocateHostSegment(parentHost, seg)
			m.exactByDir[parentHost][seg] = hostSeg
			m.usedLowerByDir[parentHost][strings.ToLower(hostSeg)] = seg
		}
		hostParts = append(hostParts, hostSeg)
		parentHost = path.Join(parentHost, hostSeg)
	}

	hostRel := strings.Join(hostParts, "/")
	if hostRel != cleaned {
		m.hostToOrig[hostRel] = cleaned
	}
	return hostRel
}

func (m *HostPathMapper) allocateHostSegment(parentHost, origSeg string) string {
	used := m.usedLowerByDir[parentHost]
	if !NeedsWindowsEscape(origSeg) {
		if existing, taken := used[strings.ToLower(origSeg)]; !taken || existing == origSeg {
			return origSeg
		}
	}

	// Build readable NTFS-safe stem + deterministic hash suffix so no two distinct POSIX names collide.
	var b strings.Builder
	for _, r := range origSeg {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	stem := strings.TrimRight(b.String(), " .")
	if stem == "" {
		stem = "node"
	}
	checkStem := stem
	if dot := strings.IndexByte(checkStem, '.'); dot >= 0 {
		checkStem = checkStem[:dot]
	}
	if winReservedNames[strings.ToUpper(checkStem)] {
		stem = "_" + stem
	}
	if len(stem) > 40 {
		stem = stem[:40]
		stem = strings.TrimRight(stem, " .")
		if stem == "" {
			stem = "node"
		}
	}

	sum := sha256.Sum256([]byte(origSeg))
	suffix := hex.EncodeToString(sum[:4])
	candidate := stem + "__of_" + suffix
	for i := 2; ; i++ {
		if existing, taken := used[strings.ToLower(candidate)]; !taken || existing == origSeg {
			return candidate
		}
		candidate = stem + "__of_" + suffix + "_" + strconv.Itoa(i)
	}
}

// MapCopy returns nil if no entries required escaping, or a fresh copy of hostRel -> origRel.
func (m *HostPathMapper) MapCopy() map[string]string {
	if len(m.hostToOrig) == 0 {
		return nil
	}
	out := make(map[string]string, len(m.hostToOrig))
	for k, v := range m.hostToOrig {
		out[k] = v
	}
	return out
}

// HasHostPathMappings reports whether this context contains Windows-escaped host paths.
func (b *ContextBundle) HasHostPathMappings() bool {
	return b != nil && len(b.Meta.HostPathMap) > 0
}

// OrigPath maps an NTFS worktree relative POSIX path back to its original POSIX path inside the image.
// Supports exact matches as well as newly created child files inside an escaped parent directory.
func (b *ContextBundle) OrigPath(hostRelPosix string) string {
	cleaned := strings.Trim(filepath.ToSlash(hostRelPosix), "/")
	if cleaned == "" || cleaned == "." || b == nil || len(b.Meta.HostPathMap) == 0 {
		return cleaned
	}
	if orig, ok := b.Meta.HostPathMap[cleaned]; ok {
		return orig
	}
	// Check if an ancestor directory was mapped (e.g., user added a file inside an escaped folder)
	parts := strings.Split(cleaned, "/")
	for i := len(parts) - 1; i > 0; i-- {
		prefix := strings.Join(parts[:i], "/")
		if origPrefix, ok := b.Meta.HostPathMap[prefix]; ok {
			return origPrefix + "/" + strings.Join(parts[i:], "/")
		}
	}
	return cleaned
}

// HostPath resolves an original POSIX path inside the image to its NTFS worktree relative path.
// Supports exact matches as well as child paths nested under an escaped ancestor directory.
func (b *ContextBundle) HostPath(origRelPosix string) string {
	cleaned := strings.Trim(filepath.ToSlash(origRelPosix), "/")
	if cleaned == "" || cleaned == "." || b == nil || len(b.Meta.HostPathMap) == 0 {
		return cleaned
	}
	for hostRel, orig := range b.Meta.HostPathMap {
		if orig == cleaned {
			return hostRel
		}
	}
	parts := strings.Split(cleaned, "/")
	for i := len(parts) - 1; i > 0; i-- {
		prefix := strings.Join(parts[:i], "/")
		for hostRel, orig := range b.Meta.HostPathMap {
			if orig == prefix {
				return hostRel + "/" + strings.Join(parts[i:], "/")
			}
		}
	}
	return cleaned
}
