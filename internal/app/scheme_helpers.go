package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/scheme"
)

func inferPartitionNameFromPath(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	base = strings.TrimSpace(base)
	if base == "" {
		return "partition"
	}
	return base
}

func toStringMap(raw any, vars map[string]string) (map[string]string, error) {
	out := make(map[string]string)
	switch typed := raw.(type) {
	case map[string]any:
		for k, v := range typed {
			out[strings.TrimSpace(k)] = scheme.SubstituteString(fmt.Sprint(v), vars)
		}
	case map[any]any:
		for k, v := range typed {
			out[strings.TrimSpace(fmt.Sprint(k))] = scheme.SubstituteString(fmt.Sprint(v), vars)
		}
	case map[string]string:
		for k, v := range typed {
			out[strings.TrimSpace(k)] = scheme.SubstituteString(v, vars)
		}
	default:
		return nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop.set 必须是键值映射格式。", fmt.Sprintf("%T", raw))
	}
	return out, nil
}

func toStringSlice(raw any, vars map[string]string) []string {
	if raw == nil {
		return nil
	}
	var out []string
	switch typed := raw.(type) {
	case []any:
		for _, v := range typed {
			out = append(out, scheme.SubstituteString(fmt.Sprint(v), vars))
		}
	case []string:
		for _, v := range typed {
			out = append(out, scheme.SubstituteString(v, vars))
		}
	case string:
		if s := strings.TrimSpace(typed); s != "" {
			out = append(out, scheme.SubstituteString(s, vars))
		}
	}
	return out
}

func copyFileWithSHA256(ctx context.Context, src, dst string) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", 0, err
	}
	return streamCopyWithSHA256(ctx, in, out, dst)
}

func copyFileToUniqueWithSHA256(ctx context.Context, src, dir, stem, ext string) (string, string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", "", 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", "", 0, err
	}
	defer in.Close()
	out, dst, err := createUniqueFile(dir, stem, ext)
	if err != nil {
		return "", "", 0, err
	}
	sha, n, err := streamCopyWithSHA256(ctx, in, out, dst)
	if err != nil {
		return "", "", 0, err
	}
	return dst, sha, n, nil
}

func streamCopyWithSHA256(ctx context.Context, in io.Reader, out *os.File, dst string) (string, int64, error) {
	h := sha256.New()
	buf := make([]byte, 256<<10)
	var total int64
	var cErr error
	for {
		if err := ctx.Err(); err != nil {
			cErr = err
			break
		}
		nr, rErr := in.Read(buf)
		if nr > 0 {
			nw, wErr := out.Write(buf[:nr])
			total += int64(nw)
			_, _ = h.Write(buf[:nw])
			if wErr != nil {
				cErr = wErr
				break
			}
			if nw != nr {
				cErr = io.ErrShortWrite
				break
			}
		}
		if rErr != nil {
			if rErr != io.EOF {
				cErr = rErr
			}
			break
		}
	}
	closeErr := out.Close()
	if cErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if cErr != nil {
			return "", 0, cErr
		}
		return "", 0, closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func createUniqueFile(dir, stem, ext string) (*os.File, string, error) {
	candidate := filepath.Join(dir, stem+ext)
	if f, err := os.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		return f, candidate, nil
	} else if !errors.Is(err, os.ErrExist) {
		return nil, "", err
	}
	for n := 2; n < 10000; n++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, n, ext))
		if f, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
			return f, next, nil
		} else if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	fallback := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext))
	f, err := os.OpenFile(fallback, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, "", err
	}
	return f, fallback, nil
}

func allocateUniqueDir(dir, stem string) (string, error) {
	candidate := filepath.Join(dir, stem)
	if err := os.Mkdir(candidate, 0o755); err == nil {
		return candidate, nil
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	for n := 2; n < 10000; n++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d", stem, n))
		if err := os.Mkdir(next, 0o755); err == nil {
			return next, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	fallback := filepath.Join(dir, fmt.Sprintf("%s_%d", stem, time.Now().UnixNano()))
	if err := os.Mkdir(fallback, 0o755); err != nil {
		return "", err
	}
	return fallback, nil
}

func initialSchemeCheckpointSteps(pipeline []scheme.PipelineStep, partitions []string) []checkpoint.StepRecord {
	// If the pipeline uses for_each_partition without an explicit partition list, leaf step indices
	// depend on the partitions discovered dynamically by unpack_package; UpsertStep populates them cleanly.
	for _, st := range pipeline {
		if st.Step == "for_each_partition" && len(partitions) == 0 {
			return []checkpoint.StepRecord{}
		}
		if st.When != nil {
			return []checkpoint.StepRecord{}
		}
	}
	var out []checkpoint.StepRecord
	leafSeq := 0
	var walk func(steps []scheme.PipelineStep, part string)
	walk = func(steps []scheme.PipelineStep, part string) {
		for _, st := range steps {
			if st.Step == "for_each_partition" {
				for _, p := range partitions {
					if t := strings.TrimSpace(p); t != "" {
						walk(st.Steps, t)
					}
				}
				continue
			}
			leafSeq++
			key := fmt.Sprintf("step-%02d-%s", leafSeq, st.Step)
			label := st.Step
			if part != "" {
				key += ":" + part
				label = fmt.Sprintf("%s (%s)", st.Step, part)
			}
			out = append(out, checkpoint.StepRecord{
				Key:    key,
				Label:  label,
				Status: checkpoint.StepPending,
			})
		}
	}
	walk(pipeline, "")
	return out
}

func resolveVerifiedSchemeSteps(steps []checkpoint.StepRecord, hasState bool) map[string]checkpoint.StepRecord {
	verifiedCompleted := make(map[string]checkpoint.StepRecord)

	// Identify the final completed step that wrote each OutputPath so earlier edits to the same file
	// (e.g. two edit_prop steps modifying build.prop) validate against the final owner's disk hash
	// instead of falsely failing against an overwritten intermediate hash.
	lastOwnerByPath := make(map[string]int)
	for i := range steps {
		st := &steps[i]
		if st.Status == checkpoint.StepCompleted && strings.TrimSpace(st.OutputPath) != "" {
			lastOwnerByPath[pathIdentity(st.OutputPath)] = i
		}
	}

	ownerIntactCache := make(map[int]bool)
	checkOwnerIntact := func(idx int) bool {
		if ok, cached := ownerIntactCache[idx]; cached {
			return ok
		}
		st := &steps[idx]
		ok := schemeArtifactIntact(st.OutputPath, st.BytesWritten, st.SHA256)
		ownerIntactCache[idx] = ok
		return ok
	}

	demote := func(st *checkpoint.StepRecord) {
		st.Status = checkpoint.StepPending
		st.OutputPath = ""
		st.SHA256 = ""
		st.BytesWritten = 0
		st.ErrorMessage = ""
	}

	earlierInvalidated := false
	for i := range steps {
		st := &steps[i]
		if st.Status == checkpoint.StepSkipped {
			continue
		}
		if st.Status != checkpoint.StepCompleted {
			earlierInvalidated = true
			continue
		}
		if earlierInvalidated {
			demote(st)
			continue
		}
		if !hasState && stepProducesPipelineState(st.Key) {
			demote(st)
			earlierInvalidated = true
			continue
		}
		if strings.TrimSpace(st.OutputPath) != "" {
			ownerIdx := lastOwnerByPath[pathIdentity(st.OutputPath)]
			if !checkOwnerIntact(ownerIdx) {
				demote(st)
				earlierInvalidated = true
				continue
			}
		}
		verifiedCompleted[st.Key] = *st
	}
	return verifiedCompleted
}

func stepProducesPipelineState(stepKey string) bool {
	return strings.Contains(stepKey, "-unpack_package") ||
		strings.Contains(stepKey, "-unpack_image") ||
		strings.Contains(stepKey, "-repack_image") ||
		strings.Contains(stepKey, "-repack_super") ||
		strings.Contains(stepKey, "-sign_avb") ||
		strings.Contains(stepKey, "-repack_package") ||
		strings.Contains(stepKey, "-inject_root")
}

func dirInventoryDigest(dir string) (int64, string, bool) {
	cleanDir := filepath.Clean(dir)
	type fileRec struct {
		rel  string
		size int64
		hash string
	}
	var recs []fileRec
	var totalBytes int64
	err := filepath.WalkDir(cleanDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(cleanDir, p)
		if rErr != nil {
			return rErr
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(p)
			recs = append(recs, fileRec{rel: rel, size: -1, hash: "sym:" + target})
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return iErr
		}
		sz := info.Size()
		totalBytes += sz
		var edgeHash string
		if f, oErr := os.Open(p); oErr == nil {
			h := sha256.New()
			if sz <= 64<<10 {
				_, _ = io.Copy(h, io.LimitReader(f, 64<<10))
			} else {
				var buf [4096]byte
				if n, _ := f.ReadAt(buf[:], 0); n > 0 {
					_, _ = h.Write(buf[:n])
				}
				if n, _ := f.ReadAt(buf[:], sz-int64(len(buf))); n > 0 {
					_, _ = h.Write(buf[:n])
				}
			}
			_ = f.Close()
			edgeHash = hex.EncodeToString(h.Sum(nil)[:8])
		}
		recs = append(recs, fileRec{rel: rel, size: sz, hash: edgeHash})
		return nil
	})
	if err != nil || len(recs) == 0 {
		return 0, "", false
	}
	slices.SortFunc(recs, func(a, b fileRec) int {
		return strings.Compare(a.rel, b.rel)
	})
	h := sha256.New()
	fmt.Fprintf(h, "count=%d\n", len(recs))
	for _, r := range recs {
		fmt.Fprintf(h, "%s|%d|%s\n", r.rel, r.size, r.hash)
	}
	return totalBytes, hex.EncodeToString(h.Sum(nil)), true
}

func schemeArtifactIntact(path string, expectedSize int64, expectedSHA string) bool {
	fi, err := os.Stat(filepath.Clean(path))
	if err != nil {
		return false
	}
	if fi.IsDir() {
		// Directory artifacts must have a verified completion inventory digest recorded on completion;
		// merely checking non-empty would falsely skip truncated/partial worktrees.
		if !strings.HasPrefix(expectedSHA, "dir:") {
			return false
		}
		actualBytes, actualHash, ok := dirInventoryDigest(path)
		if !ok {
			return false
		}
		if expectedSize > 0 && actualBytes != expectedSize {
			return false
		}
		return strings.EqualFold("dir:"+actualHash, expectedSHA)
	}
	if expectedSize > 0 && fi.Size() != expectedSize {
		return false
	}
	if expectedSHA != "" {
		sum, ok := fileSHA256(path)
		if !ok || !strings.EqualFold(sum, expectedSHA) {
			return false
		}
	}
	return true
}

func fileSHA256(path string) (string, bool) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func collectUniquePartitionSlots(state *scheme.PipelineState, repackedOnly bool) []scheme.PartitionSlot {
	if state == nil || len(state.PartitionSlots) == 0 {
		return nil
	}
	keys := make([]string, 0, len(state.PartitionSlots))
	for k := range state.PartitionSlots {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	seen := make(map[string]bool, len(keys))
	out := make([]scheme.PartitionSlot, 0, len(keys))
	for _, k := range keys {
		slot := state.PartitionSlots[k]
		if repackedOnly {
			if strings.TrimSpace(slot.RepackedImage) == "" {
				continue
			}
			id := pathIdentity(slot.RepackedImage)
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, slot)
			continue
		}
		if strings.TrimSpace(slot.WorkTree) == "" {
			continue
		}
		id := pathIdentity(slot.WorkTree)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, slot)
	}
	return out
}

type slotMemberMapping struct {
	Slot   scheme.PartitionSlot
	Member string
}

func resolveFastbootMembersFromSlots(preview fastboot.Preview, state *scheme.PipelineState, slots []scheme.PartitionSlot) ([]slotMemberMapping, error) {
	imgByMember := make(map[string]fastboot.Image, len(preview.Images))
	imgByPart := make(map[string]fastboot.Image, len(preview.Images))
	for _, img := range preview.Images {
		imgByMember[img.Member] = img
		imgByPart[strings.ToLower(inferPartitionNameFromPath(img.Name))] = img
	}
	seenMember := make(map[string]bool, len(slots))
	out := make([]slotMemberMapping, 0, len(slots))
	for _, slot := range slots {
		if strings.TrimSpace(slot.RepackedImage) == "" {
			continue
		}
		member := ""
		if state != nil && state.PackageMembers != nil {
			if m, ok := state.PackageMembers[slot.Partition]; ok {
				if _, exists := imgByMember[m]; exists {
					member = m
				}
			}
		}
		if member == "" {
			if img, ok := imgByPart[strings.ToLower(slot.Partition)]; ok {
				member = img.Member
			}
		}
		if member == "" && slot.SourceImage != "" {
			base := strings.ToLower(inferPartitionNameFromPath(slot.SourceImage))
			if img, ok := imgByPart[base]; ok {
				member = img.Member
			}
		}
		if member == "" {
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("原线刷包中未找到与回打包分区 %q 对应的归档成员。", slot.Partition), slot.Partition)
		}
		if seenMember[member] {
			continue
		}
		seenMember[member] = true
		out = append(out, slotMemberMapping{
			Slot:   slot,
			Member: member,
		})
	}
	if len(out) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "没有可写入线刷包的替换分区镜像。", "")
	}
	return out, nil
}

func buildFastbootReplacementsFromSlots(preview fastboot.Preview, state *scheme.PipelineState, slots []scheme.PartitionSlot) ([]fastboot.Replacement, error) {
	mappings, err := resolveFastbootMembersFromSlots(preview, state, slots)
	if err != nil {
		return nil, err
	}
	repls := make([]fastboot.Replacement, 0, len(mappings))
	for _, m := range mappings {
		repls = append(repls, fastboot.Replacement{
			Member: m.Member,
			Source: m.Slot.RepackedImage,
		})
	}
	return repls, nil
}

func resolveScriptPackageMemberPath(pkgPath string, state *scheme.PipelineState, slot scheme.PartitionSlot) string {
	// Level 1: exact recorded PackageMembers relative path inside script package.
	if state != nil && state.PackageMembers != nil {
		if member := strings.TrimSpace(state.PackageMembers[slot.Partition]); member != "" {
			rel := filepath.FromSlash(strings.TrimLeft(member, "/"))
			if filepath.IsLocal(rel) {
				cand := filepath.Join(pkgPath, rel)
				if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
					return cand
				}
			}
		}
	}
	// Level 2: direct images/<partition>.img
	direct := filepath.Join(pkgPath, "images", slot.Partition+".img")
	if fi, err := os.Stat(direct); err == nil && !fi.IsDir() {
		return direct
	}
	// Level 3: fallback walk matching <partition>.img or <sourceImage base>.img inside script package.
	wantNames := map[string]bool{
		strings.ToLower(slot.Partition + ".img"): true,
	}
	if slot.SourceImage != "" {
		wantNames[strings.ToLower(inferPartitionNameFromPath(slot.SourceImage)+".img")] = true
	}
	var found string
	_ = filepath.WalkDir(pkgPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return nil
		}
		if wantNames[strings.ToLower(d.Name())] {
			found = p
		}
		return nil
	})
	return found
}

// reserveUniqueFilePath atomically claims a unique file path using O_CREATE|O_EXCL so concurrent
// repack/sign/export tasks can never race and overwrite each other's output.
func reserveUniqueFilePath(dir, stem, ext string) (string, error) {
	f, path, err := createUniqueFile(dir, stem, ext)
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func makeUnclaimedStagePath(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	p := f.Name()
	_ = f.Close()
	_ = os.Remove(p)
	return p, nil
}

func moveDirEntriesInto(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := os.Rename(filepath.Join(srcDir, ent.Name()), filepath.Join(dstDir, ent.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyDirRecursive(ctx context.Context, srcDir, dstDir string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, wErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			linkTarget, lErr := os.Readlink(path)
			if lErr != nil {
				return lErr
			}
			return os.Symlink(linkTarget, target)
		}
		if _, _, err := copyFileWithSHA256(ctx, path, target); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(dstDir)
		return 0, err
	}
	return count, nil
}

func emptyOrList(items []string) string {
	if len(items) == 0 {
		return "无"
	}
	return strings.Join(items, "/")
}
