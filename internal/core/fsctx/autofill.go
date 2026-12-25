package fsctx

import (
	"path"
	"strings"
)

// InferSELinuxLabel infers a default SELinux context label for a node missing an explicit
// FileContexts entry by checking regex rules, nearest ancestor directories, partition root,
// and finally the bundle's default fallback.
func (b *ContextBundle) InferSELinuxLabel(rel string) string {
	cleanRel := strings.Trim(rel, "/")
	if b == nil {
		return "u:object_r:system_file:s0"
	}
	if lbl, ok := b.FileContexts[cleanRel]; ok && lbl != "" {
		return lbl
	}
	label, exact := b.LookupSELinuxLabel(cleanRel)
	if exact && label != "" {
		return label
	}
	cur := cleanRel
	for cur != "" {
		parent := path.Dir(cur)
		if parent == "." || parent == "/" {
			parent = ""
		}
		if parent != "" {
			if lbl, ok := b.FileContexts[parent]; ok && lbl != "" {
				return lbl
			}
		}
		cur = parent
	}
	if rootLbl, ok := b.FileContexts[""]; ok && rootLbl != "" {
		return rootLbl
	}
	if label != "" {
		return label
	}
	return "u:object_r:system_file:s0"
}

// InferFsConfig produces default UID/GID/mode values for a node missing an explicit
// FsConfig entry (0:0; dirs 0755, symlinks 0777, bin/xbin executables 0755, files 0644).
func InferFsConfig(rel, nodeType string) FsConfigEntry {
	cleanRel := strings.Trim(rel, "/")
	mode := uint32(0o644)
	switch nodeType {
	case "dir":
		mode = 0o755
	case "symlink":
		mode = 0o777
	default:
		if strings.HasPrefix(cleanRel, "bin/") || strings.HasPrefix(cleanRel, "xbin/") || strings.Contains(cleanRel, "/bin/") {
			mode = 0o755
		}
	}
	return FsConfigEntry{
		RelPath:      cleanRel,
		UID:          0,
		GID:          0,
		Mode:         mode,
		Capabilities: 0,
	}
}
