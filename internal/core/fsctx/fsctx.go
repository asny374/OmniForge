// Package fsctx manages zero-loss Android partition filesystem contexts (Spec Section 1.2 & Section 3):
//   - fs_config (UID, GID, octal permissions, Linux capabilities)
//   - file_contexts (SELinux security labels)
//   - symlinks.yaml (authoritative POSIX symlink map immune to Windows attribute loss)
//   - context.yaml (original size, logical size, sparse flag, alignment, UUID, timestamp, compressor)
//   - Streaming PAX tar builder embedding UID/GID/Mode, native symlinks, and SCHILY.xattr.security.selinux
package fsctx

import (
	"archive/tar"
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
)

const CurrentSchemaVersion = 1

// Metadata is stored as human-readable context.yaml inside <partition>.ctx/.
type Metadata struct {
	SchemaVersion     int               `yaml:"schema_version" json:"schemaVersion"`
	PartitionName     string            `yaml:"partition_name" json:"partitionName"`
	FilesystemType    string            `yaml:"filesystem_type" json:"filesystemType"` // "erofs" | "ext4"
	WasSparse         bool              `yaml:"was_sparse" json:"wasSparse"`
	OriginalFileBytes int64             `yaml:"original_file_bytes" json:"originalFileBytes"`
	LogicalImageBytes int64             `yaml:"logical_image_bytes" json:"logicalImageBytes"`
	FilesystemBytes   int64             `yaml:"filesystem_bytes,omitempty" json:"filesystemBytes,omitempty"`
	SparseBlockSize   uint32            `yaml:"sparse_block_size,omitempty" json:"sparseBlockSize,omitempty"`
	BlockSize         uint32            `yaml:"block_size" json:"blockSize"`
	AlignmentBytes    int64             `yaml:"alignment_bytes" json:"alignmentBytes"`
	UUID              string            `yaml:"uuid" json:"uuid"`
	VolumeLabel       string            `yaml:"volume_label" json:"volumeLabel"`
	FixedTimestamp    int64             `yaml:"fixed_timestamp" json:"fixedTimestamp"`
	Compressor        string            `yaml:"compressor" json:"compressor"` // e.g. "lz4hc,9", "lz4", "none"
	PClusterBytes     uint32            `yaml:"pcluster_bytes" json:"pclusterBytes"`
	MountPoint        string            `yaml:"mount_point" json:"mountPoint"`
	SourceSHA256      string            `yaml:"source_sha256" json:"sourceSha256"`
	Ext4HardLinks     map[string]string `yaml:"ext4_hard_links,omitempty" json:"ext4HardLinks,omitempty"`
	Ext4SpecialNodes  []string          `yaml:"ext4_special_nodes,omitempty" json:"ext4SpecialNodes,omitempty"`
	BaselineNodes     []string          `yaml:"baseline_nodes,omitempty" json:"baselineNodes,omitempty"`
	HostPathMap       map[string]string `yaml:"host_path_map,omitempty" json:"hostPathMap,omitempty"`
}

// FsConfigEntry represents one parsed line of Android's fs_config file.
type FsConfigEntry struct {
	RelPath      string `json:"relPath"` // Normalized POSIX path without leading slash ("" for root "/")
	UID          int    `json:"uid"`
	GID          int    `json:"gid"`
	Mode         uint32 `json:"mode"`         // Octal permission bits (e.g. 0755, 0644, 0777)
	Capabilities uint64 `json:"capabilities"` // Optional capabilities=0x...
}

// ContextBundle holds the complete loaded context of an unpacked partition.
type ContextBundle struct {
	Meta         Metadata                 `json:"meta"`
	FsConfig     map[string]FsConfigEntry `json:"fsConfig"`     // Key: normalized RelPath ("" for root)
	FileContexts map[string]string        `json:"fileContexts"` // Key: normalized RelPath ("" for root) -> SELinux label
	RawRegexCtx  []RawContextLine         `json:"-"`            // Original regex lines preserved for pattern matching
	Symlinks     map[string]string        `json:"symlinks"`     // Key: normalized RelPath -> symlink target
	FsOptionsRaw string                   `json:"fsOptionsRaw"`
	// Base64 preserves the exact on-disk value, including capability flags and NUL bytes.
	SecurityXattrs map[string]map[string]string `json:"-"`
}

// RawContextLine stores an unescaped/regex line from file_contexts.
type RawContextLine struct {
	Pattern string
	Label   string
	re      *regexp.Regexp
}

// NormalizeRelPath strips leading/trailing slashes and PartitionName prefixes if present.
// Root "/" becomes "".
func NormalizeRelPath(rawPath, partitionName string) string {
	p := strings.TrimSpace(filepath.ToSlash(rawPath))
	p = strings.TrimPrefix(p, "./")
	p = strings.Trim(p, "/")
	if p == "" || p == "." {
		return ""
	}
	partClean := strings.Trim(strings.TrimSpace(partitionName), "/")
	if partClean != "" {
		if p == partClean {
			return ""
		}
		if strings.HasPrefix(p, partClean+"/") {
			return strings.TrimPrefix(p, partClean+"/")
		}
	}
	return p
}

// UnescapeFileContextPattern converts an exact-path escaped file_contexts pattern (e.g. "/etc/prop\.default")
// back to a literal POSIX path if it contains no wildcard regex operators.
func UnescapeFileContextPattern(pattern string) (literal string, isLiteral bool) {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		if ch == '\\' {
			if i+1 >= len(pattern) {
				return "", false
			}
			next := pattern[i+1]
			switch next {
			case 's':
				b.WriteByte(' ')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case '.', '+', '-', '_', '/', ' ', '(', ')', '[', ']', '{', '}', '*', '?', '^', '$', '|', '\\', '@', '=', ',':
				b.WriteByte(next)
				i++
				continue
			default:
				return "", false
			}
		}
		// Wildcard or regex grouping characters mean it's a pattern, not a pure literal path
		switch ch {
		case '*', '?', '(', ')', '[', ']', '{', '}', '|', '^', '$', '+':
			return "", false
		}
		// Unescaped '.' in regex matches any char; extract.erofs always escapes literal dots as '\.'
		if ch == '.' {
			return "", false
		}
		b.WriteByte(ch)
	}
	return b.String(), true
}

// EscapeFileContextPath escapes regex metacharacters and whitespace in a literal POSIX path for file_contexts output.
func EscapeFileContextPath(posixPath string) string {
	var b strings.Builder
	for i := 0; i < len(posixPath); i++ {
		ch := posixPath[i]
		switch ch {
		case ' ':
			b.WriteString(`\s`)
			continue
		case '\t':
			b.WriteString(`\t`)
			continue
		case '.', '+', '*', '?', '[', ']', '(', ')', '{', '}', '^', '$', '|', '\\':
			b.WriteByte('\\')
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// ParseFsConfig parses standard Android fs_config lines into a normalized map keyed by RelPath.
func ParseFsConfig(content, partitionName string) map[string]FsConfigEntry {
	out := make(map[string]FsConfigEntry)
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		//Note: paths with spaces in fs_config: last 3 or 4 tokens are uid gid mode [capabilities=...]
		capIdx := -1
		if strings.HasPrefix(fields[len(fields)-1], "capabilities=") {
			capIdx = len(fields) - 1
		}
		metaEnd := len(fields)
		if capIdx >= 0 {
			metaEnd = capIdx
		}
		if metaEnd < 4 {
			continue
		}
		modeToken := fields[metaEnd-1]
		gidToken := fields[metaEnd-2]
		uidToken := fields[metaEnd-3]
		rawPath := line
		for i := len(fields) - 1; i >= metaEnd-3; i-- {
			rawPath = strings.TrimSpace(strings.TrimSuffix(rawPath, fields[i]))
		}

		uid, err1 := strconv.Atoi(uidToken)
		gid, err2 := strconv.Atoi(gidToken)
		modeVal, err3 := strconv.ParseUint(modeToken, 8, 32)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		var caps uint64
		if capIdx >= 0 {
			capHex := strings.TrimPrefix(fields[capIdx], "capabilities=")
			caps, _ = strconv.ParseUint(capHex, 0, 64)
		}

		rel := NormalizeRelPath(rawPath, partitionName)
		out[rel] = FsConfigEntry{
			RelPath:      rel,
			UID:          uid,
			GID:          gid,
			Mode:         uint32(modeVal) & 0o7777,
			Capabilities: caps,
		}
	}
	return out
}

func isSELinuxFileTypeToken(tok string) bool {
	switch tok {
	case "--", "-d", "-l", "-c", "-b", "-s", "-p":
		return true
	default:
		return false
	}
}

func splitLastField(s string) (head, tail string) {
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	idx := strings.LastIndexFunc(s, unicode.IsSpace)
	if idx < 0 {
		return "", s
	}
	return strings.TrimRightFunc(s[:idx], unicode.IsSpace), s[idx+1:]
}

// ParseFileContexts parses SELinux file_contexts lines into literal path mappings and compiled regex patterns.
func ParseFileContexts(content, partitionName string) (map[string]string, []RawContextLine) {
	literals := make(map[string]string)
	var patterns []RawContextLine

	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rest, lastTok := splitLastField(line)
		if rest == "" {
			continue
		}
		label := strings.TrimSuffix(lastTok, "\x00")
		pat := rest
		if prefix, maybeType := splitLastField(rest); prefix != "" && isSELinuxFileTypeToken(maybeType) {
			pat = prefix
		}
		if pat == "/" {
			literals[""] = label
			continue
		}
		if lit, ok := UnescapeFileContextPattern(pat); ok {
			rel := NormalizeRelPath(lit, partitionName)
			literals[rel] = label
		}
		anchored := "^" + pat + "$"
		re, _ := regexp.Compile(anchored)
		patterns = append(patterns, RawContextLine{
			Pattern: pat,
			Label:   label,
			re:      re,
		})
	}
	return literals, patterns
}

// LookupSELinuxLabel resolves the exact SELinux label for relPath ("" for root) from ContextBundle,
// falling back to regex pattern match, nearest parent directory label, or root label.
func (b *ContextBundle) LookupSELinuxLabel(relPath string) (label string, exact bool) {
	norm := strings.Trim(relPath, "/")
	if lbl, ok := b.FileContexts[norm]; ok && lbl != "" {
		return lbl, true
	}

	// Try compiled regex patterns (last matching rule wins per SELinux convention)
	candidates := []string{"/" + norm}
	if b.Meta.PartitionName != "" && norm != "" {
		candidates = append(candidates, "/"+strings.Trim(b.Meta.PartitionName, "/")+"/"+norm)
	}
	for i := len(b.RawRegexCtx) - 1; i >= 0; i-- {
		rc := b.RawRegexCtx[i]
		if rc.re == nil {
			continue
		}
		for _, cand := range candidates {
			if rc.re.MatchString(cand) {
				return rc.Label, true
			}
		}
	}

	// Nearest ancestor inference
	cur := norm
	for cur != "" {
		parent := path.Dir(cur)
		if parent == "." || parent == "/" {
			parent = ""
		}
		if lbl, ok := b.FileContexts[parent]; ok && lbl != "" {
			return lbl, false
		}
		cur = parent
	}
	if rootLbl, ok := b.FileContexts[""]; ok && rootLbl != "" {
		return rootLbl, false
	}
	return "u:object_r:system_file:s0", false
}

// Save writes ContextBundle into ctxDir (<partition>.ctx/) in human-readable text/YAML formats.
func (b *ContextBundle) Save(ctxDir string) error {
	cleanDir := filepath.Clean(ctxDir)
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建分区上下文目录 (.ctx)。", cleanDir, err)
	}

	b.Meta.SchemaVersion = CurrentSchemaVersion
	metaBytes, err := yaml.Marshal(&b.Meta)
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "序列化 context.yaml 失败。", "", err)
	}
	if err := os.WriteFile(filepath.Join(cleanDir, "context.yaml"), metaBytes, 0o644); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入 context.yaml 失败。", cleanDir, err)
	}

	// Write canonical "/" rooted fs_config and file_contexts
	fsCfgText, fileCtxText := b.RenderCanonicalConfigs("")
	if err := os.WriteFile(filepath.Join(cleanDir, "fs_config"), []byte(fsCfgText), 0o644); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入 fs_config 失败。", cleanDir, err)
	}
	if err := os.WriteFile(filepath.Join(cleanDir, "file_contexts"), []byte(fileCtxText), 0o644); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入 file_contexts 失败。", cleanDir, err)
	}

	if b.Symlinks == nil {
		b.Symlinks = make(map[string]string)
	}
	symBytes, err := yaml.Marshal(&b.Symlinks)
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "序列化 symlinks.yaml 失败。", "", err)
	}
	if err := os.WriteFile(filepath.Join(cleanDir, "symlinks.yaml"), symBytes, 0o644); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入 symlinks.yaml 失败。", cleanDir, err)
	}

	if b.FsOptionsRaw != "" {
		if err := os.WriteFile(filepath.Join(cleanDir, "fs_options.txt"), []byte(b.FsOptionsRaw), 0o644); err != nil {
			return err
		}
	}
	if b.SecurityXattrs != nil {
		data, err := yaml.Marshal(b.SecurityXattrs)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(cleanDir, "security_xattrs.yaml"), data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// Load reads a ContextBundle back from ctxDir (<partition>.ctx/).
func Load(ctxDir string) (*ContextBundle, error) {
	cleanDir := filepath.Clean(ctxDir)
	metaRaw, err := os.ReadFile(filepath.Join(cleanDir, "context.yaml"))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少分区上下文元信息文件 context.yaml。", cleanDir, err)
	}
	var meta Metadata
	if err := yaml.Unmarshal(metaRaw, &meta); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "解析 context.yaml 失败。", cleanDir, err)
	}
	if meta.SchemaVersion > CurrentSchemaVersion {
		return nil, apperr.New(apperr.CodeSchemaIncompatible, "分区上下文版本高于当前程序支持的版本。", fmt.Sprintf("schema=%d", meta.SchemaVersion))
	}

	fsCfgRaw, err := os.ReadFile(filepath.Join(cleanDir, "fs_config"))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少分区权限文件 fs_config。", cleanDir, err)
	}
	fileCtxRaw, err := os.ReadFile(filepath.Join(cleanDir, "file_contexts"))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少分区 SELinux 标签文件 file_contexts。", cleanDir, err)
	}

	literals, patterns := ParseFileContexts(string(fileCtxRaw), "")
	symlinks := make(map[string]string)
	if symRaw, sErr := os.ReadFile(filepath.Join(cleanDir, "symlinks.yaml")); sErr == nil {
		if err := yaml.Unmarshal(symRaw, &symlinks); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(sErr) {
		return nil, sErr
	}
	fsOptRaw, _ := os.ReadFile(filepath.Join(cleanDir, "fs_options.txt"))
	var security map[string]map[string]string
	if data, err := os.ReadFile(filepath.Join(cleanDir, "security_xattrs.yaml")); err == nil {
		if err := yaml.Unmarshal(data, &security); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	return &ContextBundle{
		Meta:           meta,
		FsConfig:       ParseFsConfig(string(fsCfgRaw), ""),
		FileContexts:   literals,
		RawRegexCtx:    patterns,
		Symlinks:       symlinks,
		FsOptionsRaw:   string(fsOptRaw),
		SecurityXattrs: security,
	}, nil
}

// ReconcileWithTree walks workDir and ensures every present file/directory/symlink has an entry
// in FsConfig, FileContexts, and Symlinks so mkfs.erofs never aborts with missing canned fs_config.
func (b *ContextBundle) ReconcileWithTree(workDir string) error {
	cleanWork := filepath.Clean(workDir)
	if b.FsConfig == nil {
		b.FsConfig = make(map[string]FsConfigEntry)
	}
	if b.FileContexts == nil {
		b.FileContexts = make(map[string]string)
	}
	if b.Symlinks == nil {
		b.Symlinks = make(map[string]string)
	}

	if _, ok := b.FsConfig[""]; !ok {
		b.FsConfig[""] = FsConfigEntry{RelPath: "", UID: 0, GID: 0, Mode: 0o755}
	}
	if _, ok := b.FileContexts[""]; !ok {
		lbl, _ := b.LookupSELinuxLabel("")
		b.FileContexts[""] = lbl
	}

	liveSymlinks := make(map[string]string)

	err := filepath.WalkDir(cleanWork, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == cleanWork {
			return nil
		}
		rel, err := filepath.Rel(cleanWork, p)
		if err != nil {
			return err
		}
		hostRelPosix := strings.Trim(filepath.ToSlash(rel), "/")
		relPosix := b.OrigPath(hostRelPosix)

		isLink := false
		var linkTarget string
		if !d.IsDir() {
			t, ok, rErr := cygsymlink.Read(p)
			if rErr != nil {
				return rErr
			}
			if ok {
				isLink = true
				linkTarget = t
				liveSymlinks[relPosix] = linkTarget
			}
		}

		if _, exists := b.FsConfig[relPosix]; !exists {
			defaultMode := uint32(0o644)
			if d.IsDir() {
				defaultMode = 0o755
			} else if isLink {
				defaultMode = 0o777
			} else if strings.HasPrefix(relPosix, "bin/") || strings.HasPrefix(relPosix, "xbin/") || strings.Contains(relPosix, "/bin/") {
				defaultMode = 0o755
			}
			b.FsConfig[relPosix] = FsConfigEntry{
				RelPath: relPosix,
				UID:     0,
				GID:     0,
				Mode:    defaultMode,
			}
		}

		if _, exists := b.FileContexts[relPosix]; !exists {
			lbl, _ := b.LookupSELinuxLabel(relPosix)
			b.FileContexts[relPosix] = lbl
		}
		return nil
	})
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "同步目录树与分区上下文失败。", cleanWork, err)
	}

	b.Symlinks = liveSymlinks
	return nil
}

// RenderCanonicalConfigs formats deterministic fs_config and file_contexts text files.
// When mountPrefix is empty (mount-point "/"), entries are formatted with a leading "/" (matching extract.erofs
// and mkfs.erofs default mount-point "/"). When mountPrefix is non-empty (e.g. "opcust" for --mount-point=/opcust),
// fs_config uses "opcust/<rel>" and file_contexts uses "/opcust/<escaped_rel>".
func (b *ContextBundle) RenderCanonicalConfigs(mountPrefix string) (fsConfigText string, fileContextsText string) {
	mp := strings.Trim(strings.TrimSpace(mountPrefix), "/")

	keys := make([]string, 0, len(b.FsConfig))
	for k := range b.FsConfig {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var fsBuilder strings.Builder
	for _, k := range keys {
		ent := b.FsConfig[k]
		var pathCol string
		if k == "" {
			fsBuilder.WriteString(fmt.Sprintf("/ %d %d %04o", ent.UID, ent.GID, ent.Mode))
			if ent.Capabilities != 0 {
				fsBuilder.WriteString(fmt.Sprintf(" capabilities=0x%x", ent.Capabilities))
			}
			fsBuilder.WriteByte('\n')
			if mp != "" {
				fsBuilder.WriteString(fmt.Sprintf("%s %d %d %04o", mp, ent.UID, ent.GID, ent.Mode))
				if ent.Capabilities != 0 {
					fsBuilder.WriteString(fmt.Sprintf(" capabilities=0x%x", ent.Capabilities))
				}
				fsBuilder.WriteByte('\n')
			}
			continue
		}
		if mp != "" {
			pathCol = mp + "/" + k
		} else {
			pathCol = "/" + k
		}
		fsBuilder.WriteString(fmt.Sprintf("%s %d %d %04o", pathCol, ent.UID, ent.GID, ent.Mode))
		if ent.Capabilities != 0 {
			fsBuilder.WriteString(fmt.Sprintf(" capabilities=0x%x", ent.Capabilities))
		}
		fsBuilder.WriteByte('\n')
	}

	ctxKeys := make([]string, 0, len(b.FileContexts))
	for k := range b.FileContexts {
		ctxKeys = append(ctxKeys, k)
	}
	sort.Strings(ctxKeys)

	var ctxBuilder strings.Builder
	// Preserve non-literal regex rules first so exact literal paths below always take precedence.
	if mp == "" && len(b.RawRegexCtx) > 0 {
		for _, rc := range b.RawRegexCtx {
			if rc.Pattern == "" || rc.Label == "" {
				continue
			}
			if _, isLit := UnescapeFileContextPattern(rc.Pattern); !isLit {
				ctxBuilder.WriteString(fmt.Sprintf("%s %s\n", rc.Pattern, rc.Label))
			}
		}
	}
	for _, k := range ctxKeys {
		lbl := b.FileContexts[k]
		if lbl == "" {
			continue
		}
		if k == "" {
			ctxBuilder.WriteString(fmt.Sprintf("/ %s\n", lbl))
			if mp != "" {
				ctxBuilder.WriteString(fmt.Sprintf("/%s %s\n", EscapeFileContextPath(mp), lbl))
			}
			continue
		}
		var fullPosix string
		if mp != "" {
			fullPosix = "/" + mp + "/" + k
		} else {
			fullPosix = "/" + k
		}
		ctxBuilder.WriteString(fmt.Sprintf("%s %s\n", EscapeFileContextPath(fullPosix), lbl))
	}

	return fsBuilder.String(), ctxBuilder.String()
}

// ResolveSecurityXattrs returns raw security.selinux and security.capability xattr bytes for relPosix,
// preserving exact base64-recorded SecurityXattrs (e.g. V3 capabilities or inheritable masks) when present,
// and falling back to FileContexts / EncodeVfsCapV2 only when raw xattrs are absent.
func (b *ContextBundle) ResolveSecurityXattrs(relPosix string) (selinux, capability []byte, err error) {
	cfg := b.FsConfig[relPosix]
	lbl := b.FileContexts[relPosix]
	rawMap := b.SecurityXattrs[relPosix]

	if encoded, ok := rawMap["security.selinux"]; ok && encoded != "" {
		raw, dErr := base64.StdEncoding.DecodeString(encoded)
		if dErr != nil {
			return nil, nil, apperr.Wrap(apperr.CodeConfigParseFailed, "解码 security.selinux 原始扩展属性失败。", relPosix, dErr)
		}
		if lbl == "" || strings.TrimRight(string(raw), "\x00") == lbl {
			selinux = raw
		}
	}
	if len(selinux) == 0 && lbl != "" {
		selinux = append([]byte(lbl), 0)
	}

	if encoded, ok := rawMap["security.capability"]; ok && encoded != "" {
		raw, dErr := base64.StdEncoding.DecodeString(encoded)
		if dErr != nil {
			return nil, nil, apperr.Wrap(apperr.CodeConfigParseFailed, "解码 security.capability 原始扩展属性失败。", relPosix, dErr)
		}
		if len(raw) > 0 {
			capability = raw
		}
	}
	if len(capability) == 0 && cfg.Capabilities != 0 {
		capability = EncodeVfsCapV2(cfg.Capabilities)
	}
	return selinux, capability, nil
}

// WritePAXTar streams workDir + ContextBundle into a deterministic POSIX PAX tar archive.
// It converts Cygwin !<symlink> files into genuine tar.TypeSymlink entries and embeds
// exact UID, GID, Mode, mtime, SCHILY.xattr.security.selinux, and SCHILY.xattr.security.capability.
func (b *ContextBundle) WritePAXTar(workDir string, w io.Writer) error {
	cleanWork := filepath.Clean(workDir)

	tw := tar.NewWriter(w)
	defer tw.Close()

	mtime := time.Unix(1700000000, 0).UTC()
	if b.Meta.FixedTimestamp > 0 {
		mtime = time.Unix(b.Meta.FixedTimestamp, 0).UTC()
	}

	// Collect and sort all relative paths for 100% deterministic ordering
	type nodeItem struct {
		relPosix string
		fullPath string
		isDir    bool
	}
	var items []nodeItem
	err := filepath.WalkDir(cleanWork, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == cleanWork {
			items = append(items, nodeItem{relPosix: "", fullPath: p, isDir: true})
			return nil
		}
		rel, err := filepath.Rel(cleanWork, p)
		if err != nil {
			return err
		}
		hostRel := strings.Trim(filepath.ToSlash(rel), "/")
		items = append(items, nodeItem{
			relPosix: b.OrigPath(hostRel),
			fullPath: p,
			isDir:    d.IsDir(),
		})
		return nil
	})
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "扫描目录树构建 Tar 流失败。", cleanWork, err)
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].relPosix < items[j].relPosix
	})

	copyBuf := make([]byte, 256*1024)

	for _, it := range items {
		cfg := b.FsConfig[it.relPosix]

		pax := map[string]string{}
		selinuxRaw, capRaw, xErr := b.ResolveSecurityXattrs(it.relPosix)
		if xErr != nil {
			return xErr
		}
		if len(selinuxRaw) > 0 {
			pax["SCHILY.xattr.security.selinux"] = string(selinuxRaw)
		}
		if len(capRaw) > 0 {
			pax["SCHILY.xattr.security.capability"] = string(capRaw)
		}

		tarName := "./"
		if it.relPosix != "" {
			tarName = it.relPosix
			if it.isDir && !strings.HasSuffix(tarName, "/") {
				tarName += "/"
			}
		}

		if it.isDir {
			hdr := &tar.Header{
				Typeflag:   tar.TypeDir,
				Name:       tarName,
				Mode:       int64(cfg.Mode),
				Uid:        cfg.UID,
				Gid:        cfg.GID,
				ModTime:    mtime,
				Format:     tar.FormatPAX,
				PAXRecords: pax,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return apperr.Wrap(apperr.CodeImageRepackFailed, "写入目录 Tar 头失败。", tarName, err)
			}
			continue
		}

		// Check if symlink (either recorded or Cygwin cookie / OS symlink)
		target, isLink, rErr := cygsymlink.Read(it.fullPath)
		if rErr != nil {
			return apperr.Wrap(apperr.CodeImageRepackFailed, "读取符号链接状态失败。", it.fullPath, rErr)
		}
		if isLink {
			linkMode := int64(cfg.Mode)
			if linkMode == 0 {
				linkMode = 0o777
			}
			hdr := &tar.Header{
				Typeflag:   tar.TypeSymlink,
				Name:       tarName,
				Linkname:   target,
				Mode:       linkMode,
				Uid:        cfg.UID,
				Gid:        cfg.GID,
				ModTime:    mtime,
				Format:     tar.FormatPAX,
				PAXRecords: pax,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return apperr.Wrap(apperr.CodeImageRepackFailed, "写入符号链接 Tar 头失败。", tarName, err)
			}
			continue
		}

		st, err := os.Stat(it.fullPath)
		if err != nil {
			return apperr.Wrap(apperr.CodeImageRepackFailed, "读取文件状态失败。", it.fullPath, err)
		}
		hdr := &tar.Header{
			Typeflag:   tar.TypeReg,
			Name:       tarName,
			Size:       st.Size(),
			Mode:       int64(cfg.Mode),
			Uid:        cfg.UID,
			Gid:        cfg.GID,
			ModTime:    mtime,
			Format:     tar.FormatPAX,
			PAXRecords: pax,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return apperr.Wrap(apperr.CodeImageRepackFailed, "写入普通文件 Tar 头失败。", tarName, err)
		}

		f, err := os.Open(it.fullPath)
		if err != nil {
			return apperr.Wrap(apperr.CodeImageRepackFailed, "打开打包源文件失败。", it.fullPath, err)
		}
		_, cpErr := io.CopyBuffer(tw, f, copyBuf)
		_ = f.Close()
		if cpErr != nil {
			return apperr.Wrap(apperr.CodeImageRepackFailed, "流式写入 Tar 文件内容失败。", it.fullPath, cpErr)
		}
	}

	if err := tw.Close(); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "封装 Tar 流尾部失败。", "", err)
	}
	return nil
}

// EncodeVfsCapV2 encodes a 64-bit Linux capability mask into the 20-byte VFS_CAP_REVISION_2 xattr layout.
func EncodeVfsCapV2(caps uint64) []byte {
	const vfsCapRevision2 = 0x02000000
	const vfsCapFlagsEffective = 0x000001
	var raw [20]byte
	binary.LittleEndian.PutUint32(raw[0:4], vfsCapRevision2|vfsCapFlagsEffective)
	binary.LittleEndian.PutUint32(raw[4:8], uint32(caps&0xFFFFFFFF))
	binary.LittleEndian.PutUint32(raw[8:12], 0)
	binary.LittleEndian.PutUint32(raw[12:16], uint32((caps>>32)&0xFFFFFFFF))
	binary.LittleEndian.PutUint32(raw[16:20], 0)
	return raw[:]
}
