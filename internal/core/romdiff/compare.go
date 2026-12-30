// Package romdiff compares two Xiaomi archives or two unpacked directory trees.
package romdiff

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
)

type Entry struct {
	Kind         string `json:"kind"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256,omitempty"`
	Target       string `json:"target,omitempty"`
	Format       string `json:"format,omitempty"`
	LogicalBytes int64  `json:"logicalBytes,omitempty"`
	Filesystem   string `json:"filesystem,omitempty"`
	AVB          string `json:"avb,omitempty"`
}

type Change struct {
	Path        string          `json:"path"`
	Status      string          `json:"status"`
	Category    string          `json:"category,omitempty"`
	DeltaBytes  int64           `json:"deltaBytes,omitempty"`
	DiffHint    string          `json:"diffHint,omitempty"`
	PropChanges []PropKeyChange `json:"propChanges,omitempty"`
	Before      *Entry          `json:"before,omitempty"`
	After       *Entry          `json:"after,omitempty"`
}

type Summary struct {
	Mode              string `json:"mode"`
	Left              string `json:"left"`
	Right             string `json:"right"`
	LeftSHA           string `json:"leftSha256,omitempty"`
	RightSHA          string `json:"rightSha256,omitempty"`
	Added             int    `json:"added"`
	Removed           int    `json:"removed"`
	Modified          int    `json:"modified"`
	Same              int    `json:"same"`
	Partitions        int    `json:"partitions"`
	ChangedPartitions int    `json:"changedPartitions"`
}

type Report struct {
	Summary
	CategoryCounts map[string]int        `json:"categoryCounts,omitempty"`
	PropSummaries  []PropFileDiffSummary `json:"propSummaries,omitempty"`
	Entries        []Change              `json:"entries"`
}

type inventory map[string]*Entry

func Compare(ctx context.Context, mode, left, right, scratch string, progress func(float64, string)) (Report, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	if mode != "archive" && mode != "directory" || strings.TrimSpace(left) == "" || strings.TrimSpace(right) == "" {
		return Report{}, apperr.New(apperr.CodeInvalidPath, "请选择两个线刷包或两个解包目录。", mode)
	}
	result := Report{
		Summary:        Summary{Mode: mode, Left: left, Right: right},
		CategoryCounts: make(map[string]int),
		Entries:        []Change{},
	}
	load := func(src, label string, base float64) (inventory, string, error) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		progress(base, "正在检查"+label)
		tick := func(p int) { progress(base+float64(p)*0.46, "正在计算"+label+"的 SHA-256") }
		if mode == "archive" {
			return archive(ctx, src, scratch, tick)
		}
		files, err := directory(ctx, src, tick)
		return files, "", err
	}
	a, sha, err := load(left, "基准", 0)
	if err != nil {
		return Report{}, err
	}
	result.LeftSHA = sha
	b, sha, err := load(right, "对照", 46)
	if err != nil {
		return Report{}, err
	}
	result.RightSHA = sha
	progress(93, "正在按相对路径核对条目")
	names := make([]string, 0, len(a)+len(b))
	for k := range a {
		names = append(names, k)
	}
	for k := range b {
		if a[k] == nil {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	// List all partitions first, then changed files, so the bounded GUI preview
	// gives priority to changes in flashable images.
	for _, k := range names {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		old, next := a[k], b[k]
		partition := old != nil && old.Format != "" || next != nil && next.Format != ""
		if partition {
			result.Partitions++
		}
		row := Change{Path: k, Before: old, After: next}
		switch {
		case old == nil:
			row.Status = "added"
			result.Added++
		case next == nil:
			row.Status = "removed"
			result.Removed++
		case *old != *next:
			row.Status = "modified"
			result.Modified++
		default:
			result.Same++
			if !partition {
				continue
			}
			row.Status = "same"
		}
		if partition && row.Status != "same" {
			result.ChangedPartitions++
		}
		row.Category = ClassifyCategory(k, old, next)
		var bSize, aSize int64
		if old != nil {
			bSize = old.Bytes
		}
		if next != nil {
			aSize = next.Bytes
		}
		row.DeltaBytes = aSize - bSize
		if row.Status != "same" {
			result.CategoryCounts[row.Category]++
		}
		row.DiffHint = buildChangeHint(&row)
		result.Entries = append(result.Entries, row)
	}
	slices.SortStableFunc(result.Entries, func(a, b Change) int { return a.rank() - b.rank() })

	// Enrich changed .prop files with exact key-level diffs (up to 30 files) so users
	// immediately see every modified/added/removed prop key without extra clicks.
	propEnriched := 0
	for i := range result.Entries {
		row := &result.Entries[i]
		if row.Status == "same" || row.Category != "prop" || propEnriched >= 30 {
			continue
		}
		if diff, dErr := InspectFileDiff(ctx, mode, left, right, row.Path); dErr == nil && len(diff.PropChanges) > 0 {
			row.PropChanges = diff.PropChanges
			row.DiffHint = fmt.Sprintf("Prop 变更 %d 项（+%d / -%d 行）", len(diff.PropChanges), diff.AddedLines, diff.RemovedLines)
			result.PropSummaries = append(result.PropSummaries, PropFileDiffSummary{
				Path:    row.Path,
				Status:  row.Status,
				Changes: diff.PropChanges,
			})
			propEnriched++
		}
	}
	return result, ctx.Err()
}

func (c Change) rank() int {
	if c.Status == "same" {
		return 2
	}
	if c.Before != nil && c.Before.Format != "" || c.After != nil && c.After.Format != "" {
		return 0
	}
	return 1
}

func archive(ctx context.Context, src, scratch string, tick func(int)) (inventory, string, error) {
	before, err := os.Lstat(src)
	if err != nil || !before.Mode().IsRegular() {
		return nil, "", apperr.Wrap(apperr.CodeInvalidPath, "请选择可读取的固件压缩包。", src, err)
	}
	if strings.HasSuffix(strings.ToLower(src), ".zip") {
		return zipArchiveInventory(ctx, src, before, tick)
	}
	preview, members, err := fastboot.InspectInventory(ctx, src, scratch, tick)
	if err != nil {
		return nil, "", err
	}
	if err := unchanged(src, before); err != nil {
		return nil, "", err
	}
	images := make(map[string]fastboot.Image, len(preview.Images))
	root := path.Dir(path.Dir(preview.Images[0].Member))
	for _, img := range preview.Images {
		if path.Dir(path.Dir(img.Member)) != root {
			return nil, "", apperr.New(apperr.CodeUnsupportedFormat, "包内存在多个线刷包根目录，请分别对比。", src)
		}
		images[img.Member] = img
	}
	avb := make(map[string]string)
	for _, v := range preview.AVB.VBMeta {
		desc := v.Issue
		if m := v.Metadata; m != nil {
			desc = fmt.Sprintf("%s · %s · %s · 回滚 %d (位置 %d) · flags %d · 公钥 %s", v.Kind, m.Algorithm, m.SignatureStatus, m.RollbackIndex, m.RollbackLocation, m.Flags, m.PublicKeySHA256)
		}
		avb[v.Member] = desc
	}
	for _, ref := range preview.AVB.References {
		part := fmt.Sprintf("%s → %s", path.Base(ref.VBMetaMember), ref.Kind)
		if ref.KeyMatches != nil {
			part += fmt.Sprintf(" · 公钥匹配 %t", *ref.KeyMatches)
		}
		avb[ref.Member] = strings.TrimPrefix(avb[ref.Member]+" / "+part, " / ")
	}
	entries := make(inventory, len(members))
	for member, item := range members {
		name := member
		if root != "." {
			relative, inside := strings.CutPrefix(member, root+"/")
			if inside {
				name = relative
			} else {
				name = "/" + member
			}
		}
		entry := &Entry{Kind: item.Kind, Bytes: item.Bytes, SHA256: item.SHA256, Target: item.Target}
		if img, ok := images[member]; ok {
			entry.Format = "Raw"
			if img.Sparse {
				entry.Format = "Sparse"
			}
			entry.LogicalBytes = img.LogicalBytes
			if img.FormatIssue {
				entry.Format = "格式异常"
				entry.LogicalBytes = 0
			}
			entry.Filesystem = img.Filesystem
			entry.AVB = avb[member]
		}
		entries[name] = entry
	}
	return entries, preview.SHA256, nil
}

func zipArchiveInventory(ctx context.Context, src string, before fs.FileInfo, tick func(int)) (inventory, string, error) {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return nil, "", apperr.Wrap(apperr.CodeCorruptedInput, "无法打开 ZIP 固件压缩包。", src, err)
	}
	defer zr.Close()
	// Compute whole archive SHA-256
	af, err := os.Open(src)
	if err != nil {
		return nil, "", apperr.Wrap(apperr.CodeInvalidPath, "无法读取 ZIP 文件。", src, err)
	}
	ah := sha256.New()
	_, hashErr := io.Copy(ah, af)
	_ = af.Close()
	if hashErr != nil {
		return nil, "", hashErr
	}
	archiveSHA := hex.EncodeToString(ah.Sum(nil))

	entries := make(inventory, len(zr.File))
	total := len(zr.File)
	var totalZipDecomp int64
	const maxZipDiffDecompBytes int64 = 16 << 30 // 16 GiB cumulative zip hash cap
	for i, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if len(entries) >= 250000 {
			return nil, "", fmt.Errorf("超过 250000 个条目")
		}
		name := strings.TrimPrefix(path.Clean(filepath.ToSlash(f.Name)), "./")
		name = strings.TrimPrefix(name, "/")
		if name == "" || name == "." {
			continue
		}
		entry := &Entry{Kind: "file", Bytes: int64(f.UncompressedSize64)}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, rErr := f.Open()
			if rErr == nil {
				b, _ := io.ReadAll(io.LimitReader(rc, 4096))
				_ = rc.Close()
				entry.Kind = "symlink"
				entry.Target = string(b)
				entry.Bytes = int64(len(b))
			}
		} else if f.UncompressedSize64 <= 64<<20 {
			const maxEntryHashBytes int64 = 64 << 20
			rc, rErr := f.Open()
			if rErr == nil {
				h := sha256.New()
				var n int64
				var cpErr error
				buf := make([]byte, 32<<10)
				for {
					if cErr := ctx.Err(); cErr != nil {
						_ = rc.Close()
						return nil, "", cErr
					}
					nr, rReadErr := rc.Read(buf)
					if nr > 0 {
						n += int64(nr)
						totalZipDecomp += int64(nr)
						if n > maxEntryHashBytes || (maxZipDiffDecompBytes > 0 && totalZipDecomp > maxZipDiffDecompBytes) {
							_ = rc.Close()
							return nil, "", apperr.New(apperr.CodeCorruptedInput, "对比 ZIP 归档实际解压体积超出安全上限，已中止以防解压炸弹。", name)
						}
						_, _ = h.Write(buf[:nr])
					}
					if rReadErr == io.EOF {
						break
					}
					if rReadErr != nil {
						cpErr = rReadErr
						break
					}
				}
				_ = rc.Close()
				if cpErr == nil {
					entry.Bytes = n
					entry.SHA256 = hex.EncodeToString(h.Sum(nil))
				}
			}
		} else {
			entry.SHA256 = fmt.Sprintf("crc32:%08x", f.CRC32)
		}
		entries[name] = entry
		if tick != nil && total > 0 {
			tick((i + 1) * 100 / total)
		}
	}
	if err := unchanged(src, before); err != nil {
		return nil, "", err
	}
	return entries, archiveSHA, nil
}

func unchanged(name string, initial fs.FileInfo) error {
	now, err := os.Lstat(name)
	if err != nil || !os.SameFile(initial, now) || initial.Size() != now.Size() || !initial.ModTime().Equal(now.ModTime()) {
		return apperr.Wrap(apperr.CodeCorruptedInput, "对比期间输入发生变化，请重新对比。", name, err)
	}
	return nil
}

func directory(ctx context.Context, src string, tick func(int)) (inventory, error) {
	root, err := os.OpenRoot(src)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法打开解包目录。", src, err)
	}
	defer root.Close()
	entries := make(inventory)
	var names []string
	var total, done int64
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if len(entries) >= 250000 {
			return fmt.Errorf("超过 250000 个条目")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		local := filepath.FromSlash(name)
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := root.Readlink(local)
			if err != nil {
				return err
			}
			entries[name] = &Entry{Kind: "symlink", Target: target}
		case info.Mode().IsRegular():
			entries[name] = &Entry{Kind: "file", Bytes: info.Size()}
			names = append(names, name)
			total += info.Size()
		default:
			return fmt.Errorf("unsupported file type %s", name)
		}
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "目录包含无法读取的条目或超过 25 万个文件。", src, err)
	}
	buf := make([]byte, 256<<10)
	last := -1
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := entries[name]
		sum, err := hashFile(ctx, root, filepath.FromSlash(name), entry.Bytes, buf, func(n int) {
			done += int64(n)
			percent := int(100 * float64(done) / float64(max(total, 1)))
			if percent > last {
				tick(percent)
				last = percent
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "文件无法读取或对比期间发生变化。", name, err)
		}
		entry.SHA256 = sum
	}
	return entries, nil
}

func hashFile(ctx context.Context, root *os.Root, name string, size int64, buf []byte, advance func(int)) (string, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return "", fmt.Errorf("changed file %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", fmt.Errorf("changed file %s", name)
	}
	h := sha256.New()
	var count int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		count += int64(n)
		advance(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, after) || count != size || after.Size() != size || !after.ModTime().Equal(info.ModTime()) {
		return "", fmt.Errorf("changed file %s", name)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
