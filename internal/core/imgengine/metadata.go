package imgengine

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/diskfs/go-diskfs/backend"
	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	"github.com/erofs/go-erofs"

	"omniforge/internal/core/fsctx"
)

// FilesystemInHeader identifies filesystems supported by the inode inspector.
// The header starts at byte zero of the logical (unsparsed) image.
func FilesystemInHeader(header []byte) string {
	if len(header) >= int(superblockOff)+4 && binary.LittleEndian.Uint32(header[superblockOff:]) == erofsSuperMagic {
		return "erofs"
	}
	if len(header) >= int(superblockOff)+58 && binary.LittleEndian.Uint16(header[superblockOff+56:]) == ext4SuperMagic {
		return "ext4"
	}
	return ""
}

type FilesystemMetadata struct {
	Context   fsctx.ContextBundle
	Inventory map[string]fs.FileMode
}

// ReadFilesystemMetadata reads directory entries, inode attributes and security
// xattrs. It uses no host work tree and does not open regular file payloads.
// An empty filesystem type indicates an unrecognized image.
func ReadFilesystemMetadata(ctx context.Context, src io.ReaderAt, size int64, partition string) (FilesystemMetadata, error) {
	var result FilesystemMetadata
	kind, err := withImageFS(src, size, func(kind string, image fs.FS, readNode func(string, fs.DirEntry) (metadataNode, error)) error {
		result = FilesystemMetadata{Context: fsctx.ContextBundle{Meta: fsctx.Metadata{PartitionName: partition, FilesystemType: kind}}}
		return result.scan(ctx, func(name string) ([]fs.DirEntry, error) { return fs.ReadDir(image, name) }, readNode)
	})
	if err != nil || kind == "" {
		result = FilesystemMetadata{Context: fsctx.ContextBundle{Meta: fsctx.Metadata{PartitionName: partition, FilesystemType: kind}}}
	}
	return result, err
}

func withImageFS(src io.ReaderAt, size int64, visit func(string, fs.FS, func(string, fs.DirEntry) (metadataNode, error)) error) (string, error) {
	var header [2048]byte
	n, err := src.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return "", err
	}
	kind := FilesystemInHeader(header[:n])

	if kind == "" {
		return kind, nil
	}
	if n < len(header) {
		return kind, io.ErrUnexpectedEOF
	}
	var summary ImageSummary
	parseSuperblockBytes(header[superblockOff:], &summary)
	if summary.TotalBlocks == 0 || summary.TotalBlocks > uint64(size)/uint64(summary.BlockSize) {
		return kind, fmt.Errorf("文件系统声明的大小超出镜像范围")
	}

	section := io.NewSectionReader(src, 0, size)
	var tree fs.FS
	var readNode func(string, fs.DirEntry) (metadataNode, error)
	switch kind {
	case "ext4":
		sb := header[superblockOff:]
		groupBlocks := uint64(binary.LittleEndian.Uint32(sb[32:36]))
		descriptorSize := uint64(32)
		if binary.LittleEndian.Uint32(sb[96:100])&0x80 != 0 {
			descriptorSize = uint64(binary.LittleEndian.Uint16(sb[254:256]))
		}
		if groupBlocks == 0 || descriptorSize < 32 || descriptorSize > uint64(summary.BlockSize) ||
			(summary.TotalBlocks+groupBlocks-1)/groupBlocks > (64<<20)/descriptorSize {
			return kind, fmt.Errorf("ext4 块组描述符超出体检支持范围")
		}
		image, err := ext4.Read(file.New(metadataFile{section}, true), size, 0, 512)
		if err != nil {
			return kind, err
		}
		defer image.Close()
		tree = image
		readNode = func(name string, _ fs.DirEntry) (metadataNode, error) { return readExt4Node(image, name) }
	case "erofs":
		image, err := erofs.Open(section, erofs.WithCompressedMetadata())
		if err != nil {
			return kind, err
		}
		tree = image
		readNode = func(name string, entry fs.DirEntry) (metadataNode, error) { return readErofsNode(image, name, entry) }
	}
	return kind, visit(kind, tree, readNode)
}

// metadataFile lets diskfs use a read-only section of any logical image.
type metadataFile struct{ *io.SectionReader }

func (metadataFile) Close() error               { return nil }
func (metadataFile) Stat() (fs.FileInfo, error) { return nil, backend.ErrNotSuitable }

type metadataNode struct {
	mode  fs.FileMode
	inode uint64
	uid   uint32
	gid   uint32
	attrs map[string][]byte
}

func readExt4Node(image *ext4.FileSystem, name string) (metadataNode, error) {
	info, err := image.Stat(name)
	if err != nil {
		return metadataNode{}, err
	}
	stat, ok := info.Sys().(*ext4.StatT)
	if !ok || stat == nil {
		return metadataNode{}, fmt.Errorf("无法读取 ext4 节点元数据 %q", name)
	}
	attrs, err := image.GetXattr(name)
	return metadataNode{mode: info.Mode(), inode: uint64(stat.Ino), uid: stat.UID, gid: stat.GID, attrs: attrs}, err
}

func readErofsNode(image fs.FS, name string, entry fs.DirEntry) (metadataNode, error) {
	var info fs.FileInfo
	var err error
	if entry == nil {
		info, err = fs.Stat(image, name)
	} else {
		info, err = entry.Info()
	}
	if err != nil {
		return metadataNode{}, err
	}
	stat, ok := info.Sys().(*erofs.Stat)
	if !ok || stat == nil {
		return metadataNode{}, fmt.Errorf("无法读取 EROFS 节点元数据 %q", name)
	}
	node := metadataNode{mode: info.Mode(), inode: uint64(stat.Ino), uid: stat.UID, gid: stat.GID}
	for _, key := range []string{"security.selinux", "security.capability"} {
		if value, found := stat.Xattrs[key]; found {
			if node.attrs == nil {
				node.attrs = make(map[string][]byte, 2)
			}
			node.attrs[key] = []byte(value)
		}
	}
	return node, nil
}

func (m *FilesystemMetadata) scan(ctx context.Context, readDir func(string) ([]fs.DirEntry, error), readNode func(string, fs.DirEntry) (metadataNode, error)) error {
	m.Inventory = make(map[string]fs.FileMode)
	m.Context.FsConfig = make(map[string]fsctx.FsConfigEntry)
	m.Context.FileContexts = make(map[string]string)
	m.Context.SecurityXattrs = make(map[string]map[string]string)
	seenDirs := make(map[uint64]struct{})
	var walk func(string, fs.DirEntry) error
	walk = func(name string, entry fs.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		const maxAuditNodes = 500_000
		if len(m.Inventory) >= maxAuditNodes {
			return fmt.Errorf("文件系统超过单分区体检节点上限（%d）", maxAuditNodes)
		}
		node, err := readNode(name, entry)
		if err != nil {
			return fmt.Errorf("读取节点 %q: %w", name, err)
		}
		rel := name
		if name == "." {
			rel = ""
		}
		if _, duplicate := m.Inventory[rel]; duplicate {
			return fmt.Errorf("重复的文件系统路径 %q", name)
		}
		m.Inventory[rel] = node.mode
		m.Context.FsConfig[rel] = fsctx.FsConfigEntry{RelPath: rel, UID: int(node.uid), GID: int(node.gid),
			Mode: extractUnixPermBits(node.mode), Capabilities: decodeVfsCapV2(node.attrs["security.capability"])}
		if label := trimCString(node.attrs["security.selinux"]); label != "" {
			m.Context.FileContexts[rel] = label
		}
		for _, key := range []string{"security.selinux", "security.capability"} {
			if value, found := node.attrs[key]; found {
				if m.Context.SecurityXattrs[rel] == nil {
					m.Context.SecurityXattrs[rel] = make(map[string]string, 2)
				}
				m.Context.SecurityXattrs[rel][key] = base64.StdEncoding.EncodeToString(value)
			}
		}
		if !node.mode.IsDir() {
			return nil
		}
		if _, duplicate := seenDirs[node.inode]; duplicate {
			return fmt.Errorf("目录 %q 引用了已检查的目录节点", name)
		}
		seenDirs[node.inode] = struct{}{}
		entries, err := readDir(name)
		if err != nil {
			return fmt.Errorf("读取目录 %q: %w", name, err)
		}
		for _, child := range entries {
			base := child.Name()
			if base == "." || base == ".." {
				continue
			}
			if !fs.ValidPath(base) || strings.Contains(base, "/") {
				return fmt.Errorf("无效的目录项 %q", base)
			}
			if err := walk(path.Join(name, base), child); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(".", nil)
}
