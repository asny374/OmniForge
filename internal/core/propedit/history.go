// Package propedit edits Android property files inside unpacked partition worktrees.
package propedit

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

type Change struct {
	Key    string  `json:"key"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type Revision struct {
	ID        int       `json:"id"`
	Time      time.Time `json:"time"`
	Action    string    `json:"action"`
	RestoreID int       `json:"restoreId,omitempty"`
	BeforeSHA string    `json:"beforeSha256"`
	AfterSHA  string    `json:"afterSha256"`
	Changes   []Change  `json:"changes"`
	Edit      *Edit     `json:"edit,omitempty"`
}

type Snapshot struct {
	WorkTree   string     `json:"workTree"`
	Path       string     `json:"path"`
	SHA256     string     `json:"sha256"`
	Properties []Property `json:"properties"`
	History    []Revision `json:"history"`
}

type revisionFile struct {
	Revision
	BeforeText string `json:"beforeText"`
	AfterText  string `json:"afterText"`
}

type File struct {
	project, tree, journal *os.Root
	workTree, path         string
	lock                   *os.File
	unlock                 func()
}

const pendingName = "pending.json"

func digest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func looksLikeProp(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".prop") || name == "prop.default"
}

// Open limits editing to a registered working tree and keeps the journal in
// its state directory. The two directories can be on different volumes.
func Open(treePath, contextDir, stateDir, filePath string) (*File, error) {
	treePath, err := filepath.Abs(treePath)
	if err != nil {
		return nil, err
	}
	filePath, err = filepath.Abs(filePath)
	if err != nil {
		return nil, err
	}
	toFile, err := filepath.Rel(treePath, filePath)
	if err != nil || !filepath.IsLocal(toFile) || !looksLikeProp(filepath.Base(toFile)) {
		return nil, apperr.New(apperr.CodeInvalidPath, "请选择解包目录中的 .prop 或 prop.default 文件。", filePath)
	}
	if info, err := os.Lstat(contextDir); err != nil || !info.IsDir() {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少此解包分区的上下文目录。", treePath, err)
	}
	contextInfo, err := os.Lstat(filepath.Join(contextDir, "context.yaml"))
	if err != nil || !contextInfo.Mode().IsRegular() {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "未找到解包分区的 context.yaml。", treePath, err)
	}
	f := &File{workTree: treePath, path: toFile}
	ready := false
	defer func() {
		if !ready {
			f.Close()
		}
	}()
	f.tree, err = os.OpenRoot(treePath)
	if err != nil {
		return nil, err
	}
	if _, _, err := f.readText(); err != nil {
		return nil, err
	}
	f.project, err = os.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	fullKey := filepath.ToSlash(filepath.Join(treePath, toFile))
	legacyKey := filepath.ToSlash(filepath.Join(filepath.Base(treePath), toFile))
	if runtime.GOOS == "windows" {
		fullKey = strings.ToLower(fullKey)
		legacyKey = strings.ToLower(legacyKey)
	}
	history := filepath.Join("logs", "prop", digest(fullKey))
	legacyHistory := filepath.Join("logs", "prop", digest(legacyKey))
	// Keep reading pre-batch-52 journals inside dedicated per-worktree project-state dirs.
	if filepath.Base(filepath.Dir(stateDir)) == "project-state" {
		if _, err := f.project.Lstat(history); os.IsNotExist(err) {
			if _, lErr := f.project.Lstat(legacyHistory); lErr == nil {
				history = legacyHistory
			}
		}
	}
	if err := checkDirs(f.project, history, true); err != nil {
		return nil, err
	}
	f.journal, err = f.project.OpenRoot(history)
	if err != nil {
		return nil, err
	}
	if info, err := f.journal.Lstat("history.lock"); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("history lock is not a regular file")
	}
	f.lock, err = f.journal.OpenFile("history.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.unlock, err = lockHistory(f.lock)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "另一个任务正在使用该属性文件，请稍后重试。", toFile, err)
	}
	if err := f.recoverPending(); err != nil {
		return nil, err
	}
	ready = true
	return f, nil
}

func (f *File) Close() {
	if f.unlock != nil {
		unlock := f.unlock
		f.unlock = nil
		unlock()
	}
	if f.lock != nil {
		_ = f.lock.Close()
		f.lock = nil
	}
	if f.journal != nil {
		_ = f.journal.Close()
		f.journal = nil
	}
	if f.project != nil {
		_ = f.project.Close()
		f.project = nil
	}
	if f.tree != nil {
		_ = f.tree.Close()
		f.tree = nil
	}
}

func checkDirs(root *os.Root, path string, create bool) error {
	if path == "." {
		return nil
	}
	var current string
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if create && errors.Is(err, fs.ErrNotExist) {
			if mkdirErr := root.Mkdir(current, 0755); mkdirErr != nil && !errors.Is(mkdirErr, fs.ErrExist) {
				return mkdirErr
			}
			info, err = root.Lstat(current)
		}
		if err != nil || !info.IsDir() {
			return apperr.Wrap(apperr.CodeInvalidPath, "属性文件和修改记录必须位于普通目录。", current, err)
		}
	}
	return nil
}

func readLimited(root *os.Root, path string, limit int64) ([]byte, fs.FileMode, error) {
	info, err := root.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, 0, fmt.Errorf("non-regular file or file above the %d-byte limit", limit)
	}
	fd, err := root.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer fd.Close()
	data, err := io.ReadAll(io.LimitReader(fd, limit+1))
	if int64(len(data)) > limit {
		return nil, 0, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, info.Mode().Perm(), err
}

func (f *File) readText() (string, fs.FileMode, error) {
	if err := checkDirs(f.tree, filepath.Dir(f.path), false); err != nil {
		return "", 0, err
	}
	data, mode, err := readLimited(f.tree, f.path, maxDocumentBytes)
	if err != nil {
		return "", 0, apperr.Wrap(apperr.CodeInvalidPath, "无法读取属性文件。请选择不超过 256 KiB 的普通属性文本。", f.path, err)
	}
	if err := validateDocument(string(data)); err != nil {
		return "", 0, apperr.Wrap(apperr.CodeCorruptedInput, "属性文件需要使用 UTF-8 文本格式。", f.path, err)
	}
	return string(data), mode, nil
}

func revisionName(id int) string { return fmt.Sprintf("%012d.json", id) }

func (f *File) readRevision(name string) (revisionFile, error) {
	const maxRecordBytes = 20 * maxDocumentBytes
	data, _, err := readLimited(f.journal, name, maxRecordBytes)
	if err != nil {
		return revisionFile{}, err
	}
	var record revisionFile
	if err := json.Unmarshal(data, &record); err != nil {
		return revisionFile{}, err
	}
	if record.ID <= 0 || (name != pendingName && name != revisionName(record.ID)) ||
		digest(record.BeforeText) != record.BeforeSHA || digest(record.AfterText) != record.AfterSHA ||
		validateDocument(record.BeforeText) != nil || validateDocument(record.AfterText) != nil {
		return revisionFile{}, fmt.Errorf("invalid property history revision %q", name)
	}
	return record, nil
}

func (f *File) recoverPending() error {
	record, err := f.readRevision(pendingName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text, _, err := f.readText()
	if err != nil {
		return err
	}
	switch digest(text) {
	case record.BeforeSHA:
		return f.journal.Remove(pendingName)
	case record.AfterSHA:
		dest := revisionName(record.ID)
		if _, err := f.journal.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
			return apperr.New(apperr.CodeStateSaveFailed, "待恢复的属性修改与已有修订编号冲突。", dest)
		}
		return f.journal.Rename(pendingName, dest)
	default:
		return apperr.New(apperr.CodeStateSaveFailed, "上次保存中断，属性文件与修改前后版本均不一致。请先核对工作副本。", f.path)
	}
}

func (f *File) revisions() ([]Revision, error) {
	entries, err := fs.ReadDir(f.journal.FS(), ".")
	if err != nil {
		return nil, err
	}
	history := make([]Revision, 0, len(entries))
	for _, entry := range entries {
		n, _ := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".json"))
		if n <= 0 || entry.Name() != revisionName(n) {
			continue
		}
		record, err := f.readRevision(entry.Name())
		if err != nil {
			return nil, err
		}
		history = append(history, record.Revision)
	}
	return history, nil
}

func (f *File) Snapshot() (Snapshot, error) {
	text, _, err := f.readText()
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := f.journal.Lstat(pendingName); err == nil {
		if err := f.recoverPending(); err != nil {
			return Snapshot{}, err
		}
	}
	history, err := f.revisions()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{WorkTree: f.workTree, Path: filepath.Join(f.workTree, f.path), SHA256: digest(text), Properties: readProperties(text), History: history}, nil
}

// ExportContent pins the bytes shown in the editor before a background export.
func (f *File) ExportContent(expected string) (string, []byte, error) {
	text, _, err := f.readText()
	if err != nil {
		return "", nil, err
	}
	if expected != digest(text) {
		return "", nil, changedFileError(f.path)
	}
	return f.path, []byte(text), nil
}

func (f *File) Apply(expected string, edit Edit) (Snapshot, error) {
	text, mode, err := f.readText()
	if err != nil {
		return Snapshot{}, err
	}
	if expected != digest(text) {
		return Snapshot{}, changedFileError(f.path)
	}
	after, err := applyEdit(text, edit)
	if err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeInvalidPath, "无法保存属性。请核对属性名、当前行号与值的格式。", f.path, err)
	}
	var previous, next *string
	if edit.Line > 0 {
		for _, row := range readProperties(text) {
			if row.Line == edit.Line {
				previous = &row.Value
				break
			}
		}
	}
	if !edit.Delete {
		next = &edit.Value
	}
	revision := Revision{Action: "edit", Changes: []Change{{Key: edit.Key, Before: previous, After: next}}, Edit: &edit}
	return f.commit(expected, text, after, mode, revision)
}

// Restore creates a revision for the restored bytes. Revision zero is the
// content immediately before the first OmniForge edit.
func (f *File) Restore(expected string, id int) (Snapshot, error) {
	if id < 0 {
		return Snapshot{}, apperr.New(apperr.CodeInvalidPath, "请选择有效的历史版本。", f.path)
	}
	initial := id == 0
	if initial {
		id = 1
	}
	record, err := f.readRevision(revisionName(id))
	if err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeFileNotFound, "未找到可恢复的属性版本。", f.path, err)
	}
	text, mode, err := f.readText()
	if err != nil {
		return Snapshot{}, err
	}
	target := record.AfterText
	if initial {
		target, id = record.BeforeText, 0
	}
	revision := Revision{Action: "restore", RestoreID: id, Changes: diffProperties(text, target)}
	return f.commit(expected, text, target, mode, revision)
}

func (f *File) commit(expected, before, after string, mode fs.FileMode, revision Revision) (Snapshot, error) {
	if expected != digest(before) {
		return Snapshot{}, changedFileError(f.path)
	}
	if err := validateDocument(after); err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeStateSaveFailed, "修改后的属性文件超过可编辑大小。", f.path, err)
	}
	if after == before {
		return f.Snapshot()
	}
	if _, err := f.journal.Lstat(pendingName); err == nil {
		if err := f.recoverPending(); err != nil {
			return Snapshot{}, err
		}
	}
	history, err := f.revisions()
	if err != nil {
		return Snapshot{}, err
	}
	id := 1
	if len(history) != 0 {
		id += history[len(history)-1].ID
	}
	revision.ID, revision.Time = id, time.Now()
	revision.BeforeSHA, revision.AfterSHA = expected, digest(after)
	record := revisionFile{Revision: revision, BeforeText: before, AfterText: after}
	data, err := json.Marshal(record)
	if err != nil {
		return Snapshot{}, err
	}
	if err := writeAtomically(f.journal, pendingName, data, 0600); err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法持久化属性修改记录。", f.path, err)
	}
	// Recheck after persisting the record in case an external editor saved.
	current, _, err := f.readText()
	if err != nil || current != before {
		_ = f.journal.Remove(pendingName)
		return Snapshot{}, apperr.Wrap(apperr.CodeStateSaveFailed, "属性文件已变化，请重新读取后再保存或回退。", f.path, err)
	}
	if err := writeAtomically(f.tree, f.path, []byte(after), mode); err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法替换工程中的属性文件。", f.path, err)
	}
	if err := f.journal.Rename(pendingName, revisionName(id)); err != nil {
		return Snapshot{}, apperr.Wrap(apperr.CodeStateSaveFailed, "文件已写入，修改记录将在下次读取时恢复。", f.path, err)
	}
	return f.Snapshot()
}

func changedFileError(path string) error {
	return apperr.New(apperr.CodeStateSaveFailed, "属性文件已变化，请重新读取后再保存或回退。", path)
}

func writeAtomically(root *os.Root, name string, data []byte, mode fs.FileMode) error {
	writeMode := mode | 0o200
	if writeMode.Perm() == 0o200 {
		writeMode = 0o600
	}
	temp := filepath.Join(filepath.Dir(name), ".prop-"+rand.Text()+".tmp")
	fd, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, writeMode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err := fd.Write(data); err != nil {
		_ = fd.Close()
		return err
	}
	if err := fd.Sync(); err != nil {
		_ = fd.Close()
		return err
	}
	if err := fd.Close(); err != nil {
		return err
	}
	// On Windows, replacing a read-only target fails with ERROR_ACCESS_DENIED unless cleared first.
	if mode&0o200 == 0 {
		_ = root.Chmod(name, writeMode)
	}
	return root.Rename(temp, name)
}

func diffProperties(before, after string) []Change {
	type occurrence struct {
		key   string
		index int
	}
	newCounts := make(map[string]int)
	newValues := make(map[occurrence]string)
	newRows := readProperties(after)
	for _, row := range newRows {
		pos := occurrence{row.Key, newCounts[row.Key]}
		newValues[pos] = row.Value
		newCounts[row.Key]++
	}
	oldCounts := make(map[string]int)
	changes := make([]Change, 0)
	for _, row := range readProperties(before) {
		pos := occurrence{row.Key, oldCounts[row.Key]}
		oldCounts[row.Key]++
		if value, found := newValues[pos]; !found {
			changes = append(changes, Change{Key: row.Key, Before: &row.Value})
		} else if value != row.Value {
			changes = append(changes, Change{Key: row.Key, Before: &row.Value, After: &value})
		}
	}
	clear(newCounts)
	for _, row := range newRows {
		if newCounts[row.Key] >= oldCounts[row.Key] {
			changes = append(changes, Change{Key: row.Key, After: &row.Value})
		}
		newCounts[row.Key]++
	}
	return changes
}
