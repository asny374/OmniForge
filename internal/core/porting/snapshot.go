package porting

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// SnapshotEntry records the pre-execution state of one modified or newly created file.
type SnapshotEntry struct {
	TargetPath    string `json:"targetPath"`
	ExistedBefore bool   `json:"existedBefore"`
	BackupRelPath string `json:"backupRelPath,omitempty"`
}

// SnapshotManifest describes a point-in-time snapshot taken immediately before a card executes.
type SnapshotManifest struct {
	ID         string          `json:"id"`
	BoardID    string          `json:"boardId"`
	CardID     string          `json:"cardId"`
	CardTitle  string          `json:"cardTitle"`
	CreatedAt  string          `json:"createdAt"`
	Summary    string          `json:"summary,omitempty"`
	Entries    []SnapshotEntry `json:"entries"`
	RestoredAt string          `json:"restoredAt,omitempty"`
}

// SnapshotStore manages per-board pre-card file snapshots for safe non-destructive rollback.
type SnapshotStore struct {
	rootDir string
}

// NewSnapshotStore initializes snapshot storage under rootDir.
func NewSnapshotStore(rootDir string) (*SnapshotStore, error) {
	cleaned := filepath.Clean(strings.TrimSpace(rootDir))
	if cleaned == "" || cleaned == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "快照目录路径无效。", rootDir)
	}
	if err := safepath.CheckNoLinks(cleaned); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cleaned, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建移植快照目录。", cleaned, err)
	}
	return &SnapshotStore{rootDir: cleaned}, nil
}

// Begin creates a new empty snapshot manifest for (boardID, cardID).
func (s *SnapshotStore) Begin(boardID, cardID, cardTitle string) *SnapshotManifest {
	return &SnapshotManifest{
		ID:        NewID("snap"),
		BoardID:   boardID,
		CardID:    cardID,
		CardTitle: cardTitle,
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
		Entries:   []SnapshotEntry{},
	}
}

func validateSnapshotID(label, id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed != id {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("%s 不能为空或含首尾空白。", label), id)
	}
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\:`+"\x00") || !filepath.IsLocal(trimmed) {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("%s 包含非法路径字符或目录穿越。", label), id)
	}
	return nil
}

func (s *SnapshotStore) snapDirChecked(boardID, snapID string) (string, error) {
	if err := validateSnapshotID("boardID", boardID); err != nil {
		return "", err
	}
	if err := validateSnapshotID("snapID", snapID); err != nil {
		return "", err
	}
	dir := filepath.Join(s.rootDir, boardID, snapID)
	rel, err := filepath.Rel(s.rootDir, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", apperr.New(apperr.CodeInvalidPath, "快照目录路径越界。", snapID)
	}
	if err := safepath.CheckNoLinks(filepath.Join(dir, "snapshot.json")); err != nil {
		return "", err
	}
	return dir, nil
}

func resolveRealPathWithAncestors(absPath string) (string, error) {
	if ev, err := filepath.EvalSymlinks(absPath); err == nil && ev != "" {
		return filepath.Clean(ev), nil
	}
	cur := absPath
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(absPath), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if ev, err := filepath.EvalSymlinks(cur); err == nil && ev != "" {
			res := ev
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res), nil
		}
	}
}

func validateTargetWithinRoots(targetPath string, allowedRoots []string) (string, error) {
	if !filepath.IsAbs(targetPath) || strings.ContainsRune(targetPath, 0) {
		return "", apperr.New(apperr.CodeInvalidPath, "快照目标路径非法（必须为绝对路径）。", targetPath)
	}
	if len(allowedRoots) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "缺少合法的工作树根目录约束，已拒绝快照恢复。", targetPath)
	}
	cleanTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析快照目标路径。", targetPath, err)
	}
	// Resolve any symlink/junction on existing ancestors so parent traversal cannot escape.
	realTarget, err := resolveRealPathWithAncestors(cleanTarget)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "解析快照目标真实路径失败。", cleanTarget, err)
	}
	for _, rawRoot := range allowedRoots {
		trimmed := strings.TrimSpace(rawRoot)
		if trimmed == "" {
			continue
		}
		absRoot, rErr := filepath.Abs(filepath.Clean(trimmed))
		if rErr != nil {
			continue
		}
		realRoot, rErr := resolveRealPathWithAncestors(absRoot)
		if rErr != nil {
			continue
		}
		rel, relErr := filepath.Rel(realRoot, realTarget)
		if relErr == nil && rel != "." && filepath.IsLocal(rel) {
			// Verify no symlinks/junctions exist INSIDE root..target (while permitting OS junctions above root).
			if err := safepath.EnsureSafeTarget(absRoot, cleanTarget); err != nil {
				return "", err
			}
			return cleanTarget, nil
		}
	}
	return "", apperr.New(apperr.CodeInvalidPath, "快照目标路径超出看板工作树允许范围，已拒绝恢复。", cleanTarget)
}

func (s *SnapshotStore) snapDir(boardID, snapID string) string {
	return filepath.Join(s.rootDir, boardID, snapID)
}

// Keep distinct names on case-sensitive hosts, for both capture and rollback.
func snapshotPathKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// RecordBeforeWrite backs up targetPath (if it currently exists) before a card mutates it.
// Calling RecordBeforeWrite multiple times for the same targetPath in one snapshot is idempotent.
func (s *SnapshotStore) RecordBeforeWrite(m *SnapshotManifest, targetPath string) error {
	if s == nil || m == nil {
		return nil
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return err
	}
	if err := safepath.CheckNoLinks(absTarget); err != nil {
		return err
	}
	snapRoot, err := filepath.Abs(s.rootDir)
	if err != nil {
		return err
	}
	if rel, e := filepath.Rel(snapRoot, absTarget); e == nil && filepath.IsLocal(rel) {
		return apperr.New(apperr.CodeInvalidPath, "不能备份快照目录及其中的文件。", absTarget)
	}
	targetKey := snapshotPathKey(absTarget)
	for _, existing := range m.Entries {
		if snapshotPathKey(existing.TargetPath) == targetKey {
			return nil
		}
	}

	st, statErr := os.Lstat(absTarget)
	if os.IsNotExist(statErr) {
		m.Entries = append(m.Entries, SnapshotEntry{
			TargetPath:    absTarget,
			ExistedBefore: false,
		})
		return nil
	}
	if statErr != nil {
		return statErr
	}
	if st.IsDir() {
		// Recursively snapshot every file inside the directory so directory-level operations
		// (e.g. debloat.RemoveFromWorkTree) can be fully restored on rollback.
		// Never swallow WalkDir errors: an incomplete snapshot would leave files unrecoverable.
		// Never snapshot our own growing output tree.
		if rel, e := filepath.Rel(absTarget, snapRoot); e == nil && filepath.IsLocal(rel) {
			return apperr.New(apperr.CodeInvalidPath, "快照目录不能位于待备份目录内。", absTarget)
		}
		start := len(m.Entries)
		recorded := make(map[string]bool, start)
		for _, entry := range m.Entries {
			recorded[snapshotPathKey(entry.TargetPath)] = true
		}
		err = filepath.WalkDir(absTarget, func(p string, d os.DirEntry, wErr error) error {
			if wErr != nil {
				return apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("快照遍历目录失败（无法保证完整回滚，已中止）：%s", p), p, wErr)
			}
			// Reject links before descending or treating the entry as a file.
			if err := safepath.CheckNoLinks(p); err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return apperr.New(apperr.CodeInvalidPath, "快照仅支持普通文件。", p)
			}
			if recorded[snapshotPathKey(p)] {
				return nil
			}
			return s.recordFile(m, p)
		})
		if err != nil {
			// Roll back only the copies made during this walk. Previous
			// records may still be needed to undo earlier card operations.
			if dir, checkErr := s.snapDirChecked(m.BoardID, m.ID); checkErr == nil {
				for _, entry := range m.Entries[start:] {
					backup := filepath.Join(dir, filepath.FromSlash(entry.BackupRelPath))
					if safepath.EnsureSafeTarget(dir, backup) == nil {
						if rmErr := os.Remove(backup); rmErr != nil && !os.IsNotExist(rmErr) {
							err = fmt.Errorf("%w (清理未完成的快照失败: %v)", err, rmErr)
						}
					}
				}
			}
			m.Entries = m.Entries[:start]
		}
		return err
	}
	if !st.Mode().IsRegular() {
		return apperr.New(apperr.CodeInvalidPath, "快照仅支持普通文件。", absTarget)
	}
	return s.recordFile(m, absTarget)
}

func (s *SnapshotStore) recordFile(m *SnapshotManifest, absTarget string) error {
	dir, err := s.snapDirChecked(m.BoardID, m.ID)
	if err != nil {
		return err
	}
	filesDir := filepath.Join(dir, "files")
	if err := safepath.MkdirAllInRoot(s.rootDir, filesDir, 0o755); err != nil {
		return err
	}
	rel := fmt.Sprintf("files/%04d_%s", len(m.Entries)+1, filepath.Base(absTarget))
	dst := filepath.Join(dir, filepath.FromSlash(rel))
	if err := copyFileSimple(absTarget, dst); err != nil {
		return err
	}
	m.Entries = append(m.Entries, SnapshotEntry{
		TargetPath:    absTarget,
		ExistedBefore: true,
		BackupRelPath: rel,
	})
	return nil
}

// Commit writes the snapshot manifest JSON to disk.
func (s *SnapshotStore) Commit(m *SnapshotManifest) error {
	if s == nil || m == nil {
		return nil
	}
	dir, err := s.snapDirChecked(m.BoardID, m.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, "snapshot.json")
	tmpFile, err := os.CreateTemp(dir, ".snapshot-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(raw); err != nil {
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	committed = true
	return nil
}

// List returns all snapshots for boardID ordered newest first.
func (s *SnapshotStore) List(boardID string) ([]SnapshotManifest, error) {
	if s == nil || strings.TrimSpace(boardID) == "" {
		return []SnapshotManifest{}, nil
	}
	if err := validateSnapshotID("boardID", boardID); err != nil {
		return nil, err
	}
	boardDir := filepath.Join(s.rootDir, boardID)
	if err := safepath.CheckNoLinks(boardDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(boardDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []SnapshotManifest{}, nil
		}
		return nil, err
	}
	out := make([]SnapshotManifest, 0, len(entries))
	var skipped int
	for _, ent := range entries {
		if !ent.IsDir() {
			if safepath.CheckNoLinks(filepath.Join(boardDir, ent.Name())) != nil {
				skipped++
			}
			continue
		}
		dir, checkErr := s.snapDirChecked(boardID, ent.Name())
		if checkErr != nil {
			skipped++
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(dir, "snapshot.json"))
		if os.IsNotExist(rErr) {
			// A snapshot in progress has no published manifest yet.
			continue
		}
		var m SnapshotManifest
		if rErr != nil || json.Unmarshal(raw, &m) != nil || m.ID != ent.Name() || m.BoardID != boardID {
			skipped++
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if skipped > 0 {
		return out, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("已跳过 %d 个包含链接、不可读或清单损坏的快照。", skipped), boardID)
	}
	return out, nil
}

// Restore reverts all files recorded in snapID back to their pre-execution state.
// Every entry is validated upfront against allowedRoots (with parent symlink resolution) before
// touching any file on disk; if a mid-restore I/O failure occurs, already-restored files are
// rolled back to their pre-restore state (or an explicit per-file failure breakdown is returned).
func (s *SnapshotStore) Restore(boardID, snapID string, allowedRoots []string) (SnapshotManifest, error) {
	if s == nil {
		return SnapshotManifest{}, apperr.New(apperr.CodeInternalError, "快照服务未初始化。", "")
	}
	dir, err := s.snapDirChecked(boardID, snapID)
	if err != nil {
		return SnapshotManifest{}, err
	}
	m, err := readSnapshot(dir, boardID, snapID)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := restoreEntries(dir, m.Entries, allowedRoots); err != nil {
		return m, err
	}
	m.RestoredAt = time.Now().Format("2006-01-02 15:04:05")
	if cErr := s.Commit(&m); cErr != nil {
		return m, apperr.Wrap(apperr.CodeStateSaveFailed, "文件已回滚，但更新快照清单失败。", snapID, cErr)
	}
	return m, nil
}

func readSnapshot(dir, boardID, snapID string) (SnapshotManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		return SnapshotManifest{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的卡片执行快照。", snapID, err)
	}
	var m SnapshotManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return SnapshotManifest{}, apperr.Wrap(apperr.CodeConfigParseFailed, "快照清单损坏。", snapID, err)
	}
	if m.ID != snapID || m.BoardID != boardID {
		return SnapshotManifest{}, apperr.New(apperr.CodeConfigParseFailed, "快照清单与所在目录不匹配。", snapID)
	}
	return m, nil
}

// RevertPending compensates a failed card before its project lock is released.
// A newly-created file has no backup copy, so no snapshot directory may exist yet.
func (s *SnapshotStore) RevertPending(m *SnapshotManifest, allowedRoots []string) error {
	dir, err := s.snapDirChecked(m.BoardID, m.ID)
	if err != nil {
		return err
	}
	if err := safepath.MkdirAllInRoot(s.rootDir, dir, 0755); err != nil {
		return err
	}
	if err := restoreEntries(dir, m.Entries, allowedRoots); err != nil {
		return err
	}
	// Only remove copies generated for this attempt. Never delete a tree by name.
	for _, entry := range m.Entries {
		if !entry.ExistedBefore {
			continue
		}
		backup := filepath.Join(dir, filepath.FromSlash(entry.BackupRelPath))
		if safepath.EnsureSafeTarget(dir, backup) == nil {
			_ = os.Remove(backup)
		}
	}
	_ = os.Remove(filepath.Join(dir, "files"))
	_ = os.Remove(dir)
	return nil
}

func restoreEntries(dir string, entries []SnapshotEntry, allowedRoots []string) error {
	realSnapDir, err := resolveRealPathWithAncestors(dir)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析快照目录真实路径。", dir, err)
	}

	type validatedRestoreOp struct {
		targetPath    string
		existedBefore bool
		bakPath       string
	}
	ops := make([]validatedRestoreOp, 0, len(entries))

	// Phase 1: Full pre-validation of EVERY entry BEFORE mutating anything on disk.
	for i := len(entries) - 1; i >= 0; i-- {
		ent := entries[i]
		cleanTarget, vErr := validateTargetWithinRoots(ent.TargetPath, allowedRoots)
		if vErr != nil {
			return vErr
		}
		op := validatedRestoreOp{
			targetPath:    cleanTarget,
			existedBefore: ent.ExistedBefore,
		}
		if ent.ExistedBefore {
			cleanBakRel := filepath.Clean(filepath.FromSlash(ent.BackupRelPath))
			if cleanBakRel == "" || !filepath.IsLocal(cleanBakRel) {
				return apperr.New(apperr.CodeInvalidPath, "快照备份相对路径越界，已阻止回滚。", ent.BackupRelPath)
			}
			bakPath := filepath.Join(dir, cleanBakRel)
			if err := safepath.EnsureSafeTarget(dir, bakPath); err != nil {
				return err
			}
			realBak, bErr := resolveRealPathWithAncestors(bakPath)
			if bErr != nil {
				return apperr.Wrap(apperr.CodeInvalidPath, "无法解析快照备份文件路径。", ent.BackupRelPath, bErr)
			}
			if relCheck, rErr := filepath.Rel(realSnapDir, realBak); rErr != nil || !filepath.IsLocal(relCheck) {
				return apperr.New(apperr.CodeInvalidPath, "快照备份路径超出快照目录。", ent.BackupRelPath)
			}
			st, stErr := os.Lstat(bakPath)
			if stErr != nil || !st.Mode().IsRegular() {
				return apperr.Wrap(apperr.CodeFileNotFound, "快照备份文件缺失或类型非法，已阻止回滚。", ent.BackupRelPath, stErr)
			}
			op.bakPath = bakPath
		}
		ops = append(ops, op)
	}

	// Phase 2: Transactional apply with undo staging so mid-restore failure never leaves silent half-rollback.
	undoDir, err := os.MkdirTemp(dir, ".restore-undo-*")
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建快照回滚保护暂存目录。", dir, err)
	}
	defer os.RemoveAll(undoDir)

	type undoRecord struct {
		targetPath    string
		existedBefore bool
		undoFile      string
	}
	applied := make([]undoRecord, 0, len(ops))

	rollbackApplied := func(causeErr error, failedTarget string) error {
		var undoFailed []string
		var undoSucceeded []string
		for j := len(applied) - 1; j >= 0; j-- {
			u := applied[j]
			if !u.existedBefore {
				if rmErr := os.Remove(u.targetPath); rmErr != nil && !os.IsNotExist(rmErr) {
					undoFailed = append(undoFailed, u.targetPath)
				} else {
					undoSucceeded = append(undoSucceeded, u.targetPath)
				}
			} else {
				if cpErr := copyFileSimple(u.undoFile, u.targetPath); cpErr != nil {
					undoFailed = append(undoFailed, u.targetPath)
				} else {
					undoSucceeded = append(undoSucceeded, u.targetPath)
				}
			}
		}
		if len(undoFailed) == 0 {
			return apperr.Wrap(apperr.CodeStateSaveFailed,
				fmt.Sprintf("回滚文件 %s 失败，已自动撤销前面 %d 项恢复操作，工作树状态未损坏。", failedTarget, len(undoSucceeded)),
				failedTarget, causeErr)
		}
		return apperr.Wrap(apperr.CodeStateSaveFailed,
			fmt.Sprintf("回滚文件 %s 失败且部分撤销失败（已撤销 %d 项，未能撤销 %d 项：%s）。",
				failedTarget, len(undoSucceeded), len(undoFailed), strings.Join(undoFailed, ", ")),
			failedTarget, causeErr)
	}

	for idx, op := range ops {
		if _, vErr := validateTargetWithinRoots(op.targetPath, allowedRoots); vErr != nil {
			return rollbackApplied(vErr, op.targetPath)
		}
		uRec := undoRecord{targetPath: op.targetPath}
		if st, sErr := os.Lstat(op.targetPath); sErr == nil {
			if !st.Mode().IsRegular() {
				return rollbackApplied(apperr.New(apperr.CodeInvalidPath, "目标路径在恢复时不是普通文件。", op.targetPath), op.targetPath)
			}
			uFile := filepath.Join(undoDir, fmt.Sprintf("undo_%04d", idx))
			if cpErr := copyFileSimple(op.targetPath, uFile); cpErr != nil {
				return rollbackApplied(cpErr, op.targetPath)
			}
			uRec.existedBefore = true
			uRec.undoFile = uFile
		} else if !os.IsNotExist(sErr) {
			return rollbackApplied(sErr, op.targetPath)
		}

		if !op.existedBefore {
			if rmErr := os.Remove(op.targetPath); rmErr != nil && !os.IsNotExist(rmErr) {
				return rollbackApplied(rmErr, op.targetPath)
			}
			applied = append(applied, uRec)
			continue
		}
		if mkErr := os.MkdirAll(filepath.Dir(op.targetPath), 0o755); mkErr != nil {
			return rollbackApplied(mkErr, op.targetPath)
		}
		// Re-verify parent directory symlinks after MkdirAll before writing.
		if _, vErr := validateTargetWithinRoots(op.targetPath, allowedRoots); vErr != nil {
			return rollbackApplied(vErr, op.targetPath)
		}
		if cpErr := copyFileSimple(op.bakPath, op.targetPath); cpErr != nil {
			return rollbackApplied(cpErr, op.targetPath)
		}
		applied = append(applied, uRec)
	}

	return nil
}

// RestoreSingleFile reverts just one file inside snapID (for single-item rollback in File Patch card).
func (s *SnapshotStore) RestoreSingleFile(boardID, snapID, targetPath string, allowedRoots []string) error {
	if s == nil {
		return apperr.New(apperr.CodeInternalError, "快照服务未初始化。", "")
	}
	dir, err := s.snapDirChecked(boardID, snapID)
	if err != nil {
		return err
	}
	cleanTarget, err := validateTargetWithinRoots(targetPath, allowedRoots)
	if err != nil {
		return err
	}
	m, err := readSnapshot(dir, boardID, snapID)
	if err != nil {
		return err
	}
	key := snapshotPathKey(cleanTarget)
	for _, ent := range m.Entries {
		if snapshotPathKey(ent.TargetPath) == key {
			return restoreEntries(dir, []SnapshotEntry{ent}, allowedRoots)
		}
	}
	return apperr.New(apperr.CodeFileNotFound, "该快照中未记录指定文件。", targetPath)
}

func copyFileSimple(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".snap-copy-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	_, cpErr := io.Copy(out, in)
	syncErr := out.Sync()
	clErr := out.Close()
	if cpErr != nil || syncErr != nil || clErr != nil {
		_ = os.Remove(tmp)
		if cpErr != nil {
			return cpErr
		}
		if syncErr != nil {
			return syncErr
		}
		return clErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
