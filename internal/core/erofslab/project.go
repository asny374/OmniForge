package erofslab

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
)

type ProjectRequest struct {
	WorkTreeDir        string
	ContextDir         string
	OutputImagePath    string
	ToolsWorkDir       string
	OutputSparseMode   string // "", "keep", "raw", "sparse"
	CompressorOverride string // Optional override: "none", "lz4", "lz4hc,9", "lzma", "zstd", etc.
	PClusterOverride   uint32 // Optional override: 4096..65536 (big pcluster requires target kernel >= 5.13)
}

type ProjectRepackResult struct {
	RouteVerification
	Partition            string `json:"partition"`
	SourceSHA256         string `json:"sourceSha256"`
	Sparse               bool   `json:"sparse"`
	LogicalBytes         int64  `json:"logicalBytes"`
	OriginalLogicalBytes int64  `json:"originalLogicalBytes"`
}

// RepackProject publishes an image only after fsck and a readback of the final container.
func (l *Lab) RepackProject(ctx context.Context, req ProjectRequest, report func(float64, string)) (ProjectRepackResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	bundle, err := fsctx.Load(req.ContextDir)
	if err != nil {
		return ProjectRepackResult{}, err
	}
	if bundle.Meta.FilesystemType != "erofs" {
		return ProjectRepackResult{}, apperr.New(apperr.CodeUnsupportedFormat, "请选择 EROFS 解包工程。", bundle.Meta.FilesystemType)
	}
	wantSparse := bundle.Meta.WasSparse
	switch strings.ToLower(strings.TrimSpace(req.OutputSparseMode)) {
	case "raw":
		wantSparse = false
	case "sparse":
		wantSparse = true
	case "", "keep":
	default:
		return ProjectRepackResult{}, apperr.New(apperr.CodeInvalidPath, "不支持的输出格式选项，仅支持沿用原格式、Raw 或 Android Sparse。", req.OutputSparseMode)
	}
	if bundle.Meta.LogicalImageBytes > 0 {
		if space, sErr := sysinfo.QueryDiskSpace(filepath.Dir(req.OutputImagePath)); sErr == nil {
			need := uint64(bundle.Meta.LogicalImageBytes) * 2
			if wantSparse {
				need += uint64(bundle.Meta.LogicalImageBytes)
			}
			if space.FreeBytes < need {
				return ProjectRepackResult{}, apperr.New(apperr.CodeInsufficientSpace, "工程所在磁盘空间不足以暂存与回读校验 EROFS 成品。", fmt.Sprintf("need=%d free=%d", need, space.FreeBytes))
			}
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(req.OutputImagePath), ".erofs-build-")
	if err != nil {
		return ProjectRepackResult{}, err
	}
	defer os.RemoveAll(stage)

	report(8, "正在复制工作树并核对待打包节点")
	tree := filepath.Join(stage, "tree")
	expected, err := snapshotProject(ctx, req.WorkTreeDir, tree, bundle)
	if err != nil {
		return ProjectRepackResult{}, err
	}
	digests, err := computeTreeFileDigests(ctx, tree)
	if err != nil {
		return ProjectRepackResult{}, err
	}
	cfg := filepath.Join(stage, "context")
	if err := expected.Save(cfg); err != nil {
		return ProjectRepackResult{}, err
	}

	report(27, "正在按工程上下文回打包 EROFS")
	raw := filepath.Join(stage, "partition.raw")
	route := RouteCygwinDir
	if expected.HasHostPathMappings() {
		// Use PAX tar stream when Windows-escaped filenames exist so mkfs.erofs writes exact original POSIX names.
		route = RouteTarStream
	}
	outcome, err := l.Repack(ctx, RepackRequest{
		Route: route, WorkTreeDir: tree, ContextDir: cfg,
		OutputImagePath: raw, ToolsWorkDir: req.ToolsWorkDir,
		CompressorOverride: strings.TrimSpace(req.CompressorOverride),
		PClusterOverride:   req.PClusterOverride,
	})
	if err != nil {
		return ProjectRepackResult{}, err
	}
	report(56, "正在使用 fsck.erofs 核对结构与扩展属性")
	rv := RouteVerification{Outcome: outcome, BuildSucceeded: true}
	rv.FsckPassed, rv.FsckOutput, err = l.RunFsck(ctx, raw, req.ToolsWorkDir)
	if err != nil {
		return ProjectRepackResult{}, err
	}

	final := raw
	if wantSparse {
		sparseBlock := bundle.Meta.SparseBlockSize
		if sparseBlock == 0 {
			sparseBlock = 4096
		}
		if sparseBlock%4 != 0 || sparseBlock > 1<<20 {
			return ProjectRepackResult{}, apperr.New(apperr.CodeInvalidPath, "上下文记录的 Sparse 块大小无效（须为 4 的整数倍且不超过 1 MiB）。", req.ContextDir)
		}
		report(65, "正在生成 Android Sparse 成品")
		final = filepath.Join(stage, "partition.sparse")
		if err := sparse.SparseFromFile(ctx, raw, final, sparseBlock, nil); err != nil {
			return ProjectRepackResult{}, err
		}
	}
	report(75, "正在解回成品并核对内容、权限、标签和链接")
	verifyTree, verifyCtx := filepath.Join(stage, "verify"), filepath.Join(stage, "verify.ctx")
	got, err := l.imgEng.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: final, PartitionName: bundle.Meta.PartitionName, WorkTreeDir: verifyTree,
		ContextDir: verifyCtx, ToolsWorkDir: req.ToolsWorkDir, TempDir: stage,
	}, nil)
	if err != nil {
		return ProjectRepackResult{}, err
	}
	compareRouteAgainstBaseline(ctx, expected, digests, verifyTree, verifyCtx, true, &rv)
	if err := ctx.Err(); err != nil {
		return ProjectRepackResult{}, err
	}
	rv.OverallPassed = rv.verified()
	if !rv.OverallPassed {
		first := strings.Join(rv.Mismatches[:min(3, len(rv.Mismatches))], " ")
		return ProjectRepackResult{}, apperr.New(apperr.CodeImageRepackFailed, "EROFS 解回对账未通过。 "+first, strings.Join(rv.Mismatches, "\n"))
	}
	rv.Outcome.ImagePath = req.OutputImagePath
	rv.Outcome.ImageBytes = got.Summary.FileBytes
	rv.Outcome.ImageSHA256 = got.SourceSHA256

	report(97, "正在发布已校验的镜像")
	if err := publishVerifiedImage(final, req.OutputImagePath); err != nil {
		return ProjectRepackResult{}, err
	}
	return ProjectRepackResult{
		RouteVerification: rv, Partition: bundle.Meta.PartitionName, SourceSHA256: bundle.Meta.SourceSHA256,
		Sparse: got.WasSparse, LogicalBytes: got.LogicalBytes, OriginalLogicalBytes: bundle.Meta.LogicalImageBytes,
	}, nil
}

func publishVerifiedImage(stagedPath, outputPath string) error {
	dest, err := os.OpenFile(outputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建新的 EROFS 成品路径。", outputPath, err)
	}
	err = dest.Close()
	if err == nil {
		err = os.Rename(stagedPath, outputPath)
	}
	if err != nil {
		_ = os.Remove(outputPath)
		return apperr.Wrap(apperr.CodeImageRepackFailed, "无法发布已校验的 EROFS 镜像。", outputPath, err)
	}
	return nil
}

// snapshotProject filters out deleted metadata and records symlinks from the edited tree.
func snapshotProject(ctx context.Context, workTree, dest string, bundle *fsctx.ContextBundle) (*fsctx.ContextBundle, error) {
	root, err := os.OpenRoot(workTree)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	expected := &fsctx.ContextBundle{
		Meta: bundle.Meta, FsConfig: make(map[string]fsctx.FsConfigEntry),
		FileContexts: make(map[string]string), Symlinks: make(map[string]string),
	}
	err = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		key := ""
		if rel != "." {
			key = bundle.OrigPath(rel)
		}
		if strings.ContainsAny(key, "\r\n") {
			return apperr.New(apperr.CodeInvalidPath, "文件名无法写入 EROFS 权限清单。", key)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		nodeType := "file"
		switch {
		case entry.IsDir():
			nodeType = "dir"
			if err := os.Mkdir(target, 0755); err != nil {
				return err
			}
		case entry.Type()&fs.ModeSymlink != 0:
			nodeType = "symlink"
			link, err := root.Readlink(rel)
			if err != nil {
				return err
			}
			link = filepath.ToSlash(link)
			expected.Symlinks[key] = link
			if err := cygsymlink.Write(target, link); err != nil {
				return err
			}
		case entry.Type().IsRegular():
			if err := copyProjectFile(ctx, root, rel, entry, target); err != nil {
				return err
			}
			link, isLink, err := cygsymlink.Read(target)
			if err != nil {
				return err
			}
			if isLink {
				nodeType = "symlink"
				expected.Symlinks[key] = link
				if err := cygsymlink.Write(target, link); err != nil {
					return err
				}
			}
		default:
			return apperr.New(apperr.CodeUnsupportedFormat, "当前回打包不支持该节点类型", rel)
		}
		cfg, ok := bundle.FsConfig[key]
		if !ok {
			cfg = fsctx.InferFsConfig(key, nodeType)
		}
		expected.FsConfig[key] = cfg
		label := bundle.FileContexts[key]
		if label == "" {
			label = bundle.InferSELinuxLabel(key)
		}
		if label != "" {
			expected.FileContexts[key] = label
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return expected, nil
}

func copyProjectFile(ctx context.Context, root *os.Root, rel string, entry fs.DirEntry, target string) error {
	in, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	original, err := entry.Info()
	if err != nil {
		return err
	}
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(original, opened) {
		return fmt.Errorf("工作树节点在复制期间发生变化：%s", rel)
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(projectCopyWriter{ctx: ctx, dest: out}, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if n != opened.Size() {
		return fmt.Errorf("工作树文件大小在复制期间发生变化：%s", rel)
	}
	return closeErr
}

type projectCopyWriter struct {
	ctx  context.Context
	dest io.Writer
}

func (w projectCopyWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dest.Write(p)
}
