package imgengine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/toolset"
)

type Ext4RepackRequest struct {
	WorkTreeDir      string
	ContextDir       string
	OutputPath       string
	ToolsDir         string
	OutputSparseMode string // "", "keep", "raw", "sparse"
	SizeMode         string // "", "keep", "auto", "custom"
	AutoMarginMiB    int64  // Extra headroom in MiB when SizeMode == "auto" (default 32)
	CustomSizeMiB    int64  // Target size in MiB when SizeMode == "custom"
}

type Ext4RepackResult struct {
	ImagePath                 string `json:"imagePath"`
	Partition                 string `json:"partition"`
	Sparse                    bool   `json:"sparse"`
	ImageBytes                int64  `json:"imageBytes"`
	LogicalBytes              int64  `json:"logicalBytes"`
	FilesystemBytes           int64  `json:"filesystemBytes"`
	FilesystemSizeFromContext bool   `json:"filesystemSizeFromContext"`
	SHA256                    string `json:"sha256"`
	FilesVerified             int    `json:"filesVerified"`
	NodesVerified             int    `json:"nodesVerified"`
	SymlinksVerified          int    `json:"symlinksVerified"`
	HardLinksVerified         int    `json:"hardLinksVerified"`
	LabelledNodes             int    `json:"labelledNodes"`
	UnlabelledNodes           int    `json:"unlabelledNodes"`
	CapabilityNodes           int    `json:"capabilityNodes"`
	ToolVersion               string `json:"toolVersion"`
}

type ext4Node struct {
	fullPath, hash, target string
	linkTo                 string
	linkCount              int
	mode                   fs.FileMode
	cfg                    fsctx.FsConfigEntry
	attrs                  map[string][]byte
}

// RepackExt4 consumes the unpacked worktree and its locked context. The output
// path is published after e2fsck and a separate filesystem reader accept it.
func (e *Engine) RepackExt4(ctx context.Context, req Ext4RepackRequest, report func(float64, string)) (Ext4RepackResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	if req.WorkTreeDir == "" || req.ContextDir == "" || req.OutputPath == "" {
		return Ext4RepackResult{}, apperr.New(apperr.CodeInvalidPath, "回打包需要解包目录、上下文和新成品路径。", "")
	}
	out, err := filepath.Abs(req.OutputPath)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return Ext4RepackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "请选择未使用的 ext4 成品路径。", out, err)
	}
	bundle, err := fsctx.Load(req.ContextDir)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	meta := bundle.Meta
	if meta.FilesystemType != "ext4" {
		return Ext4RepackResult{}, apperr.New(apperr.CodeUnsupportedFormat, "该目录的原分区不是 ext4。", meta.FilesystemType)
	}
	block := int64(meta.BlockSize)
	logical, fsBytes := meta.LogicalImageBytes, meta.FilesystemBytes
	if fsBytes == 0 {
		// Older projects saved only the partition length.
		fsBytes = logical
	}
	wantSparse := meta.WasSparse
	switch strings.ToLower(strings.TrimSpace(req.OutputSparseMode)) {
	case "raw":
		wantSparse = false
	case "sparse":
		wantSparse = true
	case "", "keep":
	default:
		return Ext4RepackResult{}, apperr.New(apperr.CodeInvalidPath, "不支持的输出格式选项，仅支持沿用原格式、Raw 或 Android Sparse。", req.OutputSparseMode)
	}
	if block < 1024 || block > 65536 || block&(block-1) != 0 {
		return Ext4RepackResult{}, apperr.New(apperr.CodeContextMissing, "原分区的块大小参数无效。", req.ContextDir)
	}
	sparseBlock := meta.SparseBlockSize
	if sparseBlock == 0 {
		sparseBlock = 4096
	}
	sizeMode := strings.ToLower(strings.TrimSpace(req.SizeMode))
	alignUp := func(v, unit int64) int64 {
		if unit <= 1 {
			return v
		}
		rem := v % unit
		if rem == 0 {
			return v
		}
		return v + (unit - rem)
	}
	alignUnit := block
	if wantSparse && int64(sparseBlock) > alignUnit {
		alignUnit = int64(sparseBlock)
	}
	if meta.AlignmentBytes > 0 && meta.AlignmentBytes > alignUnit && meta.AlignmentBytes%(block) == 0 {
		alignUnit = meta.AlignmentBytes
	}
	if sizeMode == "auto" || sizeMode == "custom" {
		contentBytes, fileCount, estErr := estimateWorkTreeSize(req.WorkTreeDir)
		if estErr != nil {
			return Ext4RepackResult{}, estErr
		}
		// Reserve ext4 metadata overhead (inodes, bitmaps, superblocks, directory blocks).
		overhead := max(int64(8<<20), contentBytes/7+int64(fileCount)*4096)
		minNeeded := alignUp(contentBytes+overhead, max(alignUnit, int64(4<<20)))
		if sizeMode == "auto" {
			marginMiB := req.AutoMarginMiB
			if marginMiB <= 0 {
				marginMiB = 32
			}
			target := alignUp(minNeeded+(marginMiB<<20), max(alignUnit, int64(4<<20)))
			logical = target
			fsBytes = target
		} else {
			if req.CustomSizeMiB <= 0 {
				return Ext4RepackResult{}, apperr.New(apperr.CodeInvalidPath, "自定义 ext4 容量必须大于 0 MiB。", "")
			}
			target := alignUp(req.CustomSizeMiB<<20, alignUnit)
			if target < minNeeded {
				return Ext4RepackResult{}, apperr.New(apperr.CodeImageRepackFailed,
					fmt.Sprintf("自定义容量（%d MiB）小于当前内容及文件系统开销所需最小容量（约 %d MiB）。", req.CustomSizeMiB, (minNeeded+(1<<20)-1)/(1<<20)),
					fmt.Sprintf("custom=%d minNeeded=%d", target, minNeeded))
			}
			logical = target
			fsBytes = target
		}
	}
	if fsBytes <= 0 || fsBytes > logical || fsBytes%block != 0 ||
		meta.AlignmentBytes < 0 || (meta.AlignmentBytes > 0 && logical%meta.AlignmentBytes != 0) {
		return Ext4RepackResult{}, apperr.New(apperr.CodeContextMissing, "分区的大小、块大小或对齐参数无效。", req.ContextDir)
	}
	if wantSparse && (sparseBlock%4 != 0 || sparseBlock > 1<<20 || logical%int64(sparseBlock) != 0) {
		return Ext4RepackResult{}, apperr.New(apperr.CodeInvalidPath, "逻辑大小无法按 Sparse 块大小编码。", req.ContextDir)
	}
	report(5, "正在核对目录树、文件指纹和锁定上下文")
	nodes, err := collectExt4Nodes(ctx, req.WorkTreeDir, bundle)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	space, err := sysinfo.QueryDiskSpace(filepath.Dir(out))
	if err != nil {
		return Ext4RepackResult{}, err
	}
	// Allow space for the raw file, metadata script and optional sparse output.
	need := uint64(len(nodes))*4096 + uint64(logical)
	if wantSparse {
		need += uint64(logical) + 1<<20
	}
	if space.FreeBytes < need || logical > math.MaxInt64/4 {
		return Ext4RepackResult{}, apperr.New(apperr.CodeImageRepackFailed, "工程所在磁盘空间不足以暂存 ext4 成品。", fmt.Sprintf("required=%d free=%d", need, space.FreeBytes))
	}
	tools, err := e.tools.EnsureExt4Tools(req.ToolsDir)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".ext4-repack-")
	if err != nil {
		return Ext4RepackResult{}, err
	}
	defer os.RemoveAll(stage)
	const rawName = "filesystem.img"
	raw := filepath.Join(stage, rawName)
	root := nodes[""].cfg
	args := []string{"--unpin-program=mke2fs", "-F", "-q", "-t", "ext4", "-b", strconv.FormatInt(block, 10), "-I", "256", "-m", "0",
		"-N", strconv.Itoa(max(128, len(nodes)+32)), "-O", "^has_journal,^metadata_csum_seed,^orphan_file",
		"-E", fmt.Sprintf("root_owner=%d:%d,lazy_itable_init=0", root.UID, root.GID)}
	if meta.UUID != "" {
		args = append(args, "-U", meta.UUID)
	}
	if meta.VolumeLabel != "" {
		args = append(args, "-L", meta.VolumeLabel)
	}
	args = append(args, rawName, strconv.FormatInt(fsBytes/block, 10))
	if err := e.runExt4Tool(ctx, executil.Request{BinaryPath: tools.E2fsprogsExe, WorkDir: stage, Env: toolset.DefaultEnv(), Args: args},
		report, 20, "正在创建 ext4 文件系统"); err != nil {
		return Ext4RepackResult{}, err
	}
	if err := writeExt4BuildScript(ctx, stage, nodes); err != nil {
		return Ext4RepackResult{}, err
	}
	if err := e.runExt4Tool(ctx, executil.Request{BinaryPath: tools.DebugfsExe, RetryDLLInit: true, WorkDir: stage, Env: toolset.DefaultEnv(),
		Args: []string{"-w", "-f", "build.txt", rawName}}, report, 36, "正在写入文件、权限、符号链接和安全属性"); err != nil {
		return Ext4RepackResult{}, err
	}
	if err := e.runExt4Tool(ctx, executil.Request{BinaryPath: tools.E2fsprogsExe, WorkDir: stage, Env: toolset.DefaultEnv(),
		Args: []string{"--unpin-program=e2fsck", "-f", "-n", rawName}}, report, 62, "正在运行 e2fsck 只读结构检查"); err != nil {
		return Ext4RepackResult{}, err
	}
	if err := os.Truncate(raw, logical); err != nil {
		return Ext4RepackResult{}, err
	}
	res := Ext4RepackResult{ImagePath: out, Partition: meta.PartitionName, Sparse: wantSparse,
		LogicalBytes: logical, FilesystemBytes: fsBytes, FilesystemSizeFromContext: (sizeMode == "" || sizeMode == "keep") && meta.FilesystemBytes > 0, ToolVersion: toolset.Ext4ToolsVersion}
	report(71, "正在逐项回读文件内容、权限、链接与安全属性")
	if err := verifyExt4Repack(ctx, raw, nodes, &res); err != nil {
		return Ext4RepackResult{}, err
	}
	info, err := InspectImage(raw)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	if info.BlockSize != meta.BlockSize || info.TotalBlocks != uint64(fsBytes/block) || info.FileBytes != logical ||
		(meta.UUID != "" && !strings.EqualFold(meta.UUID, info.UUID)) || info.VolumeLabel != meta.VolumeLabel {
		return Ext4RepackResult{}, apperr.New(apperr.CodeImageRepackFailed, "成品 ext4 几何或卷标与预期参数不一致。", fmt.Sprintf("%+v", info))
	}
	result := raw
	if wantSparse {
		result = filepath.Join(stage, "partition-sparse.img")
		report(82, "正在编码并复核 Android Sparse 成品")
		if err := sparse.SparseFromFile(ctx, raw, result, sparseBlock, func(done, total int64) {
			report(82+8*float64(done)/float64(total), "正在编码 Android Sparse ext4")
		}); err != nil {
			return Ext4RepackResult{}, err
		}
		if err := checkExt4Sparse(ctx, result, raw, logical); err != nil {
			return Ext4RepackResult{}, err
		}
	}
	report(94, "正在计算成品 SHA-256")
	res.SHA256, err = streamFileSHA256(ctx, result)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	st, err := os.Stat(result)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	res.ImageBytes = st.Size()
	if err := ctx.Err(); err != nil {
		return Ext4RepackResult{}, err
	}
	destination, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return Ext4RepackResult{}, err
	}
	if err := destination.Close(); err != nil {
		_ = os.Remove(out)
		return Ext4RepackResult{}, err
	}
	if err := os.Rename(result, out); err != nil {
		_ = os.Remove(out)
		return Ext4RepackResult{}, err
	}
	report(100, "ext4 回打包与解回对账通过")
	return res, nil
}

func (e *Engine) runExt4Tool(ctx context.Context, req executil.Request, report func(float64, string), pct float64, stage string) error {
	report(pct, stage)
	req.OutputLimit, req.Timeout = 65536, time.Hour
	stopped := make(chan struct{})
	finished := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(finished)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopped:
				return
			case <-ticker.C:
				report(pct, fmt.Sprintf("%s（%s）", stage, time.Since(start).Round(time.Second)))
			}
		}
	}()
	_, err := e.runner.Run(ctx, req)
	close(stopped)
	<-finished
	return err
}

func estimateWorkTreeSize(root string) (int64, int, error) {
	var total int64
	var count int
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		count++
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			// Round regular file payload up to 4 KiB blocks to approximate ext4 allocation.
			sz := info.Size()
			total += ((sz + 4095) / 4096) * 4096
		}
		return nil
	})
	return total, count, err
}

func collectExt4Nodes(ctx context.Context, root string, bundle *fsctx.ContextBundle) (map[string]ext4Node, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]ext4Node, len(bundle.FsConfig))
	err = filepath.WalkDir(root, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = ""
			if !entry.IsDir() {
				return fmt.Errorf("ext4 worktree is not a directory")
			}
		}
		hostRel := filepath.ToSlash(rel)
		origRel := bundle.OrigPath(hostRel)
		if strings.ContainsAny(full, "\r\n\x00") || strings.ContainsAny(origRel, "\r\n\x00") {
			return apperr.New(apperr.CodeInvalidPath, "文件名无法安全传递给 ext4 工具。", origRel)
		}
		var nodeType string
		var linkTarget string
		var isSymlink bool
		var fileHash string
		if entry.IsDir() {
			nodeType = "dir"
		} else {
			target, link, err := cygsymlink.Read(full)
			if err != nil {
				return err
			}
			if link {
				if target == "" || strings.ContainsAny(target, "\r\n\x00") {
					return apperr.New(apperr.CodeUnsupportedFormat, "符号链接目标无法传递给 ext4 工具。", origRel)
				}
				nodeType = "symlink"
				isSymlink = true
				linkTarget = target
			} else {
				if !entry.Type().IsRegular() {
					return apperr.New(apperr.CodeUnsupportedFormat, "当前回打包不支持该节点类型", origRel)
				}
				nodeType = "file"
				fileHash, err = streamFileSHA256(ctx, full)
				if err != nil {
					return err
				}
			}
		}
		cfg, ok := bundle.FsConfig[origRel]
		if !ok {
			cfg = fsctx.InferFsConfig(origRel, nodeType)
		}
		if cfg.UID < 0 || cfg.GID < 0 || uint64(cfg.UID) > math.MaxUint32 || uint64(cfg.GID) > math.MaxUint32 {
			return apperr.New(apperr.CodeContextMissing, "工作目录节点的 fs_config 参数越界。", origRel)
		}
		node := ext4Node{fullPath: full, cfg: cfg, mode: entry.Type().Type(), hash: fileHash}
		if isSymlink {
			node.mode, node.target = fs.ModeSymlink, linkTarget
		}
		node.attrs = make(map[string][]byte)
		for key, encoded := range bundle.SecurityXattrs[origRel] {
			if key != "security.selinux" && key != "security.capability" {
				return fmt.Errorf("unsupported security xattr %q", key)
			}
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return err
			}
			node.attrs[key] = raw
		}
		label := bundle.FileContexts[origRel]
		if label == "" {
			if raw, exists := node.attrs["security.selinux"]; !exists || len(raw) == 0 {
				label = bundle.InferSELinuxLabel(origRel)
			}
		}
		if raw, exists := node.attrs["security.selinux"]; exists && label != "" && trimCString(raw) != label {
			return apperr.New(apperr.CodeContextMissing, "file_contexts 与原始 SELinux 属性记录不一致。", origRel)
		} else if !exists && label != "" {
			node.attrs["security.selinux"] = append([]byte(label), 0)
		}
		if raw, exists := node.attrs["security.capability"]; exists && decodeVfsCapV2(raw) != cfg.Capabilities {
			return apperr.New(apperr.CodeContextMissing, "fs_config 与原始能力位记录不一致。", origRel)
		} else if !exists && cfg.Capabilities != 0 {
			node.attrs["security.capability"] = fsctx.EncodeVfsCapV2(cfg.Capabilities)
		}
		nodes[origRel] = node
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, rel := range bundle.Meta.Ext4SpecialNodes {
		if _, exists := nodes[rel]; exists {
			return nil, apperr.New(apperr.CodeUnsupportedFormat, "当前回打包不支持该节点类型", rel)
		}
	}
	groups := make(map[string][]string)
	for member, first := range bundle.Meta.Ext4HardLinks {
		if _, exists := nodes[member]; exists {
			groups[first] = append(groups[first], member)
		}
	}
	for first, paths := range groups {
		if _, exists := nodes[first]; exists {
			paths = append(paths, first)
		}
		if len(paths) < 2 {
			continue
		}
		sort.Strings(paths)
		primary := nodes[paths[0]]
		for _, member := range paths[1:] {
			node := nodes[member]
			if node.mode != 0 || primary.mode != 0 || primary.hash != node.hash ||
				node.cfg.UID != primary.cfg.UID || node.cfg.GID != primary.cfg.GID || node.cfg.Mode != primary.cfg.Mode ||
				!maps.EqualFunc(node.attrs, primary.attrs, bytes.Equal) {
				return nil, apperr.New(apperr.CodeImageRepackFailed, "原有硬链接的文件内容或上下文不一致，无法保留链接关系。", member)
			}
			node.linkTo = paths[0]
			nodes[member] = node
		}
		primary.linkCount = len(paths)
		nodes[paths[0]] = primary
	}
	return nodes, nil
}

type ext4ContextWriter struct {
	ctx context.Context
	out io.Writer
}

func (w ext4ContextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.out.Write(p)
}

// debugfs' command parser escapes a literal quote as two consecutive quotes.
func ext4ToolArg(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func writeExt4BuildScript(ctx context.Context, stage string, nodes map[string]ext4Node) error {
	out, err := os.Create(filepath.Join(stage, "build.txt"))
	if err != nil {
		return err
	}
	defer out.Close()
	if err := os.Mkdir(filepath.Join(stage, "xattr"), 0700); err != nil {
		return err
	}
	script := bufio.NewWriter(out)
	if _, exists := nodes["lost+found"]; !exists {
		if _, err := script.WriteString("rmdir /lost+found\n"); err != nil {
			return err
		}
	}
	values := make(map[[32]byte]string)
	order := make([]string, 0, len(nodes))
	for name := range nodes {
		order = append(order, name)
	}
	sort.Strings(order)
	cwd := "/"
	for _, rel := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		node := nodes[rel]
		abs := "/" + rel
		argument := ext4ToolArg(abs)
		kind := uint32(0o100000)
		if node.mode == fs.ModeDir {
			kind = 0o040000
		}
		if node.mode == fs.ModeSymlink {
			kind = 0o120000
		}
		// This debugfs release takes a basename for write. Change to the
		// parent for creation and use absolute paths for metadata updates.
		if rel != "" && rel != "lost+found" {
			parent := path.Dir(abs)
			if parent != cwd {
				if _, err := fmt.Fprintf(script, "cd %s\n", ext4ToolArg(parent)); err != nil {
					return err
				}
				cwd = parent
			}
			base := ext4ToolArg(path.Base(abs))
			if node.linkTo != "" {
				if _, err := fmt.Fprintf(script, "ln %s %s\n", ext4ToolArg("/"+node.linkTo), base); err != nil {
					return err
				}
				continue
			}
			var err error
			switch node.mode {
			case fs.ModeDir:
				_, err = fmt.Fprintf(script, "mkdir %s\n", base)
			case fs.ModeSymlink:
				_, err = fmt.Fprintf(script, "symlink %s %s\n", base, ext4ToolArg(node.target))
			default:
				_, err = fmt.Fprintf(script, "write %s %s\n", ext4ToolArg(filepath.ToSlash(node.fullPath)), base)
			}
			if err != nil {
				return err
			}
		}
		uidLo, uidHi := node.cfg.UID&0xffff, node.cfg.UID>>16
		gidLo, gidHi := node.cfg.GID&0xffff, node.cfg.GID>>16
		if _, err := fmt.Fprintf(script, "set_inode_field %s mode %#o\nset_inode_field %s uid_lo %d\nset_inode_field %s uid_hi %d\nset_inode_field %s gid_lo %d\nset_inode_field %s gid_hi %d\n",
			argument, kind|node.cfg.Mode, argument, uidLo, argument, uidHi, argument, gidLo, argument, gidHi); err != nil {
			return err
		}
		for key, data := range node.attrs {
			sum := sha256.Sum256(data)
			name, ok := values[sum]
			if !ok {
				name = fmt.Sprintf("xattr/%d", len(values))
				if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(name)), data, 0600); err != nil {
					return err
				}
				values[sum] = name
			}
			if _, err := fmt.Fprintf(script, "ea_set -f %s %s %s\n", name, argument, key); err != nil {
				return err
			}
		}
	}
	for _, rel := range order {
		if count := nodes[rel].linkCount; count > 1 {
			if _, err := fmt.Fprintf(script, "set_inode_field %s links_count %d\n", ext4ToolArg("/"+rel), count); err != nil {
				return err
			}
		}
	}
	if err := script.Flush(); err != nil {
		return err
	}
	return out.Close()
}

func verifyExt4Repack(ctx context.Context, raw string, expected map[string]ext4Node, res *Ext4RepackResult) error {
	f, err := os.Open(raw)
	if err != nil {
		return err
	}
	defer f.Close()
	fsys, err := ext4.Read(file.New(f, true), res.LogicalBytes, 0, 512)
	if err != nil {
		return err
	}
	defer fsys.Close()
	inodes := make(map[string]uint32)
	var visit func(string) error
	visit = func(rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		node, ok := expected[rel]
		if !ok {
			return fmt.Errorf("unexpected ext4 node %q", rel)
		}
		name := rel
		if name == "" {
			name = "."
		}
		info, err := fsys.Stat(name)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*ext4.StatT)
		if !ok || info.Mode().Type() != node.mode || extractUnixPermBits(info.Mode()) != node.cfg.Mode ||
			uint32(node.cfg.UID) != stat.UID || uint32(node.cfg.GID) != stat.GID {
			return fmt.Errorf("ext4 type, permissions or ownership differ at %q (mode=%s stat=%+v expected=%+v)", rel, info.Mode(), info.Sys(), node.cfg)
		}
		attrs, err := fsys.GetXattr(name)
		if err != nil {
			return err
		}
		for _, key := range []string{"security.selinux", "security.capability"} {
			want, exists := node.attrs[key]
			raw, found := attrs[key]
			if exists != found || !bytes.Equal(want, raw) {
				return fmt.Errorf("ext4 xattr %q differs at %q", key, rel)
			}
		}
		res.NodesVerified++
		if node.linkCount > 1 || node.linkTo != "" {
			inodes[rel] = stat.Ino
		}
		if node.linkCount > 1 && int(stat.Nlink) != node.linkCount {
			return fmt.Errorf("ext4 link count differs at %q", rel)
		}
		if _, exists := attrs["security.selinux"]; exists {
			res.LabelledNodes++
		}
		if _, exists := attrs["security.capability"]; exists {
			res.CapabilityNodes++
		}
		switch node.mode {
		case fs.ModeDir:
			entries, err := fsys.ReadDir(name)
			if err != nil {
				return err
			}
			for _, child := range entries {
				if child.Name() == "." || child.Name() == ".." {
					continue
				}
				if err := visit(path.Join(rel, child.Name())); err != nil {
					return err
				}
			}
		case fs.ModeSymlink:
			target, err := fsys.ReadLink(name)
			if err != nil {
				return err
			}
			if target != node.target {
				return fmt.Errorf("ext4 symlink target differs at %q", rel)
			}
			res.SymlinksVerified++
		default:
			in, err := fsys.OpenFile(name, os.O_RDONLY)
			if err != nil {
				return err
			}
			hash := sha256.New()
			_, err = io.Copy(ext4ContextWriter{ctx, hash}, in)
			closeErr := in.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			if hex.EncodeToString(hash.Sum(nil)) != node.hash {
				return fmt.Errorf("ext4 file content differs at %q", rel)
			}
			res.FilesVerified++
		}
		return nil
	}
	if err := visit(""); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return apperr.Wrap(apperr.CodeImageRepackFailed, "成品解回内容或上下文与工程不一致。", raw, err)
	}
	if res.NodesVerified != len(expected) {
		return apperr.New(apperr.CodeImageRepackFailed, "成品解回节点数与工作目录不一致。", fmt.Sprintf("actual=%d expected=%d", res.NodesVerified, len(expected)))
	}
	for rel, node := range expected {
		if node.linkTo != "" {
			if inodes[rel] == 0 || inodes[rel] != inodes[node.linkTo] {
				return apperr.New(apperr.CodeImageRepackFailed, "成品硬链接关系与工程不一致。", rel)
			}
			res.HardLinksVerified++
		}
	}
	res.UnlabelledNodes = res.NodesVerified - res.LabelledNodes
	return nil
}

func checkExt4Sparse(ctx context.Context, sparsePath, rawPath string, logical int64) error {
	packed, err := os.Open(sparsePath)
	if err != nil {
		return err
	}
	defer packed.Close()
	s, err := packed.Stat()
	if err != nil {
		return err
	}
	index, err := sparse.OpenReaderAt(ctx, packed, s.Size())
	if err != nil {
		return err
	}
	if index == nil || index.Size() != logical {
		return apperr.New(apperr.CodeImageRepackFailed, "Sparse 成品的逻辑大小异常。", sparsePath)
	}
	raw, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer raw.Close()
	left, right := make([]byte, 1<<20), make([]byte, 1<<20)
	for pos := int64(0); pos < logical; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(logical-pos, int64(len(left)))
		if _, err := raw.ReadAt(left[:n], pos); err != nil {
			return err
		}
		if _, err := index.ReadAt(right[:n], pos); err != nil {
			return err
		}
		if !bytes.Equal(left[:n], right[:n]) {
			return apperr.New(apperr.CodeImageRepackFailed, "Sparse 解码后的内容与通过校验的 ext4 不一致。", fmt.Sprintf("offset=%d", pos))
		}
		pos += n
	}
	return nil
}
