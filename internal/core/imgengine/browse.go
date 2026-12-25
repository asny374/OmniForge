package imgengine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/semantic"
	"omniforge/internal/core/sparse"
)

const previewLimit = 64 << 10
const imagePreviewLimit = 4 << 20
const bootAnimPreviewLimit = 32 << 20
const pageSize = 100

type BrowserItem struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}
type BrowserPage struct {
	Source          string                 `json:"source"`
	Filesystem      string                 `json:"filesystem"`
	Sparse          bool                   `json:"sparse"`
	Directory       string                 `json:"directory"`
	Page            int                    `json:"page"`
	Total           int                    `json:"total"`
	Items           []BrowserItem          `json:"items"`
	File            string                 `json:"file"`
	Text            string                 `json:"text"`
	ImageDataURL    string                 `json:"imageDataUrl,omitempty"`
	ImageWidth      int                    `json:"imageWidth,omitempty"`
	ImageHeight     int                    `json:"imageHeight,omitempty"`
	ImageFormat     string                 `json:"imageFormat,omitempty"`
	BootAnimPreview *semantic.BootAnimDesc `json:"bootAnimPreview,omitempty"`
}

func validLeaf(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "/\\\x00") && len(name) <= 255
}

func Browse(ctx context.Context, source, dir, leaf string, page int) (BrowserPage, error) {
	var out BrowserPage
	if !fs.ValidPath(dir) || len(dir) > 4096 || strings.Count(dir, "/") > 127 || strings.ContainsAny(dir, "\\\x00") || leaf != "" && !validLeaf(leaf) || page < 0 || page > 2500 {
		return out, apperr.New(apperr.CodeInvalidPath, "无效的镜像内路径或页码。", dir)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	f, err := os.Open(source)
	if err != nil {
		return out, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return out, fmt.Errorf("not an image")
	}
	size := st.Size()
	var src io.ReaderAt = f
	decoded, err := sparse.OpenReaderAt(ctx, f, size)
	if err != nil {
		return out, err
	}
	if decoded != nil {
		src = decoded
		size = decoded.Size()
	}
	out = BrowserPage{Source: source, Directory: dir, Page: page, Sparse: decoded != nil, File: leaf}
	kind, err := withImageFS(src, size, func(_ string, tree fs.FS, _ func(string, fs.DirEntry) (metadataNode, error)) error {
		current := "."
		if dir != "." {
			for _, part := range strings.Split(dir, "/") {
				if !validLeaf(part) {
					return fmt.Errorf("invalid component")
				}
				list, err := browseDir(ctx, tree, current)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(list, func(item BrowserItem) bool { return item.Name == part && item.Kind == "dir" }) {
					return fmt.Errorf("not a directory")
				}
				current = path.Join(current, part)
			}
		}
		list, err := browseDir(ctx, tree, current)
		if err != nil {
			return err
		}
		out.Total = len(list)
		start := page * pageSize
		if page > 0 && start >= len(list) {
			return fmt.Errorf("page out of range")
		}
		out.Items = slices.Clone(list[start:min(len(list), start+pageSize)])
		if leaf == "" {
			return ctx.Err()
		}
		idx := slices.IndexFunc(out.Items, func(item BrowserItem) bool { return item.Name == leaf })
		invalid := func() error {
			return apperr.New(apperr.CodeUnsupportedFormat, "仅支持预览不超过 64 KiB 的 UTF-8 普通文本、不超过 4 MiB 的 PNG/JPG 图片或开机动画 ZIP。", leaf)
		}
		if idx < 0 || out.Items[idx].Kind != "file" {
			return invalid()
		}
		lowLeaf := strings.ToLower(leaf)
		// 1. Read-only PNG / JPEG wallpaper thumbnail preview (up to 4 MiB)
		if strings.HasSuffix(lowLeaf, ".png") || strings.HasSuffix(lowLeaf, ".jpg") || strings.HasSuffix(lowLeaf, ".jpeg") {
			if out.Items[idx].Size > imagePreviewLimit {
				return invalid()
			}
			input, err := tree.Open(path.Join(current, leaf))
			if err != nil {
				return err
			}
			defer input.Close()
			data, err := io.ReadAll(io.LimitReader(input, imagePreviewLimit+1))
			if err != nil || len(data) > imagePreviewLimit || int64(len(data)) != out.Items[idx].Size {
				return invalid()
			}
			url, w, h, fmtName, tErr := semantic.MakeThumbnailDataURL(data, 240)
			if tErr != nil {
				return invalid()
			}
			out.ImageDataURL = url
			out.ImageWidth = w
			out.ImageHeight = h
			out.ImageFormat = fmtName
			return ctx.Err()
		}
		// 2. Read-only bootanimation.zip thumbnail preview (up to 32 MiB)
		if strings.HasSuffix(lowLeaf, ".zip") && (strings.Contains(lowLeaf, "bootanimation") || strings.Contains(lowLeaf, "shutdownanimation")) {
			if out.Items[idx].Size > bootAnimPreviewLimit {
				return invalid()
			}
			input, err := tree.Open(path.Join(current, leaf))
			if err != nil {
				return err
			}
			defer input.Close()
			data, err := io.ReadAll(io.LimitReader(input, bootAnimPreviewLimit+1))
			if err != nil || len(data) > bootAnimPreviewLimit || int64(len(data)) != out.Items[idx].Size {
				return invalid()
			}
			desc, dErr := semantic.InspectBootAnimZipBytes(bytes.NewReader(data), int64(len(data)))
			if dErr != nil {
				return dErr
			}
			out.BootAnimPreview = &desc
			return ctx.Err()
		}
		// 3. Default UTF-8 plain text preview (up to 64 KiB)
		if out.Items[idx].Size > previewLimit {
			return invalid()
		}
		input, err := tree.Open(path.Join(current, leaf))
		if err != nil {
			return err
		}
		defer input.Close()
		data, err := io.ReadAll(io.LimitReader(input, previewLimit+1))
		if err != nil {
			return err
		}
		if len(data) > previewLimit || int64(len(data)) != out.Items[idx].Size || !utf8.Valid(data) {
			return invalid()
		}
		for _, b := range data {
			if b < 32 && b != '\t' && b != '\n' && b != '\r' {
				return invalid()
			}
		}
		out.Text = strings.TrimPrefix(string(data), "\ufeff")
		return ctx.Err()
	})
	if err != nil {
		return BrowserPage{}, err
	}
	if kind == "" {
		return BrowserPage{}, apperr.New(apperr.CodeUnsupportedFormat, "请选择 ext4 或 EROFS 单分区镜像，可使用 Android Sparse 封装。", source)
	}
	after, err := os.Stat(source)
	if err != nil || !os.SameFile(st, after) || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return BrowserPage{}, fmt.Errorf("image changed")
	}
	out.Filesystem = kind
	return out, nil
}

func browseDir(ctx context.Context, tree fs.FS, name string) ([]BrowserItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(tree, name)
	if err != nil {
		return nil, err
	}
	if len(entries) > 250000 {
		return nil, fmt.Errorf("directory too large")
	}
	items := make([]BrowserItem, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := entry.Name()
		if n == "." || n == ".." {
			continue
		}
		if !validLeaf(n) || seen[n] {
			return nil, fmt.Errorf("invalid or duplicate name")
		}
		seen[n] = true
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		kind := "special"
		switch {
		case (entry.Type()|info.Mode())&fs.ModeSymlink != 0:
			kind = "link"
		case info.IsDir():
			kind = "dir"
		case info.Mode().IsRegular() && info.Size() >= 0:
			kind = "file"
		}
		items = append(items, BrowserItem{Name: n, Kind: kind, Size: info.Size()})
	}
	slices.SortFunc(items, func(a, b BrowserItem) int {
		if a.Kind == "dir" && b.Kind != "dir" {
			return -1
		}
		if b.Kind == "dir" && a.Kind != "dir" {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items, nil
}
