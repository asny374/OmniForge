package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// partitionProject keeps editable files and exported images separate from
// the metadata used to reopen them. Legacy projects store both in one folder.
type partitionProject struct {
	Dir        string
	WorkTree   string
	ContextDir string
	StateDir   string
	Managed    bool
}

type partitionProjectRecord struct {
	SchemaVersion int    `json:"schema_version"`
	WorkTree      string `json:"work_tree"`
}

const partitionProjectFile = "project.json"

func canonicalDir(dir string) (string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	actual, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	actual = sysinfo.ExpandLongPath(actual)
	info, err := os.Stat(actual)
	if err != nil || !info.IsDir() {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "所选位置不是可用的目录。", dir, err)
	}
	return actual, nil
}

func pathIdentity(path string) string {
	path = sysinfo.ExpandLongPath(path)
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func (s *Service) partitionStateDir(workTree string) string {
	key := sha256.Sum256([]byte(pathIdentity(workTree)))
	return filepath.Join(s.projectStateRoot(), hex.EncodeToString(key[:]))
}

func (s *Service) newPartitionProject(outputRoot string) (partitionProject, error) {
	return s.newPartitionProjectNamed(outputRoot, "")
}

func (s *Service) newPartitionProjectNamed(outputRoot, partitionLabel string) (partitionProject, error) {
	if err := os.MkdirAll(outputRoot, 0755); err != nil {
		return partitionProject{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建解包输出目录。", outputRoot, err)
	}
	outputRoot, err := canonicalDir(outputRoot)
	if err != nil {
		return partitionProject{}, err
	}
	cleanLabel := sanitizeWorkspaceLabel(partitionLabel, 42)
	dir, err := createReadableDir(outputRoot, "分区解包", cleanLabel)
	if err != nil {
		return partitionProject{}, apperr.Wrap(apperr.CodeInvalidPath, "无法在所选位置创建工程子目录。", outputRoot, err)
	}
	partDirName := cleanLabel
	if partDirName == "" {
		partDirName = "分区内容"
	}
	tree := filepath.Join(dir, "work", partDirName)
	state := s.partitionStateDir(tree)
	if _, err := s.ensureInternalDir("project-state"); err != nil {
		_ = os.Remove(dir)
		return partitionProject{}, err
	}
	if err := os.Mkdir(state, 0755); err != nil {
		_ = os.Remove(dir)
		return partitionProject{}, err
	}
	return partitionProject{Dir: dir, WorkTree: tree, ContextDir: filepath.Join(state, "分区内容.ctx"), StateDir: state, Managed: true}, nil
}

func (s *Service) newNestedPartitionProject(partitionsParentDir, partitionName string) (partitionProject, error) {
	if err := os.MkdirAll(partitionsParentDir, 0755); err != nil {
		return partitionProject{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建分区解包汇总目录。", partitionsParentDir, err)
	}
	partitionsParentDir, err := canonicalDir(partitionsParentDir)
	if err != nil {
		return partitionProject{}, err
	}
	partDirName := sanitizeWorkspaceLabel(partitionName, 42)
	if partDirName == "" {
		partDirName = "分区内容"
	}
	dir, err := createNamedSubDir(partitionsParentDir, partDirName)
	if err != nil {
		return partitionProject{}, apperr.Wrap(apperr.CodeInvalidPath, "无法在工作区中创建分区目录。", partitionsParentDir, err)
	}
	tree := filepath.Join(dir, "work", partDirName)
	state := s.partitionStateDir(tree)
	if _, err := s.ensureInternalDir("project-state"); err != nil {
		_ = os.Remove(dir)
		return partitionProject{}, err
	}
	if err := os.Mkdir(state, 0755); err != nil {
		_ = os.Remove(dir)
		return partitionProject{}, err
	}
	return partitionProject{Dir: dir, WorkTree: tree, ContextDir: filepath.Join(state, "分区内容.ctx"), StateDir: state, Managed: true}, nil
}

func (p partitionProject) register() error {
	data, err := json.MarshalIndent(partitionProjectRecord{SchemaVersion: 1, WorkTree: p.WorkTree}, "", "  ")
	if err != nil {
		return err
	}
	stage, err := os.CreateTemp(p.StateDir, ".project-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	_, writeErr := stage.Write(data)
	closeErr := stage.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(stage.Name(), filepath.Join(p.StateDir, partitionProjectFile))
}

// Clean only private directories reserved for a task that did not commit.
func discardNewPartitionProject(p partitionProject) {
	for _, dir := range []string{p.Dir, p.StateDir} {
		resolved, err := canonicalDir(dir)
		if err != nil || pathIdentity(resolved) != pathIdentity(dir) {
			continue
		}
		parent, err := os.OpenRoot(filepath.Dir(resolved))
		if err == nil {
			_ = parent.RemoveAll(filepath.Base(resolved))
			_ = parent.Close()
		}
	}
}

func (s *Service) resolvePartitionProject(workTree string) (partitionProject, error) {
	if strings.TrimSpace(workTree) == "" {
		return partitionProject{}, apperr.New(apperr.CodeInvalidPath, "请选择工程的解包目录。", "")
	}
	tree, err := canonicalDir(workTree)
	if err != nil {
		return partitionProject{}, err
	}
	work := filepath.Dir(tree)
	project := filepath.Dir(work)
	if filepath.Base(work) != "work" || strings.HasSuffix(filepath.Base(tree), ".ctx") {
		return partitionProject{}, apperr.New(apperr.CodeInvalidPath, "请选择已解包工程 work 下的分区目录。", tree)
	}
	state := s.partitionStateDir(tree)
	raw, err := os.ReadFile(filepath.Join(state, partitionProjectFile))
	if err == nil {
		var record partitionProjectRecord
		if err := json.Unmarshal(raw, &record); err != nil || record.SchemaVersion != 1 ||
			pathIdentity(record.WorkTree) != pathIdentity(tree) {
			return partitionProject{}, apperr.Wrap(apperr.CodeConfigParseFailed, "程序目录中的工程记录无效。", state, err)
		}
		result := partitionProject{Dir: project, WorkTree: tree, ContextDir: filepath.Join(state, "分区内容.ctx"), StateDir: state, Managed: true}
		return result, checkPartitionContext(result.ContextDir)
	}
	if !os.IsNotExist(err) {
		return partitionProject{}, apperr.Wrap(apperr.CodeContextMissing, "无法读取程序目录中的工程记录。", state, err)
	}

	for _, legacyRoot := range []string{s.settingsMgr.Get().Paths.ProjectsDir, filepath.Join(s.dataRoot, "projects")} {
		if root, err := canonicalDir(legacyRoot); err == nil && pathIdentity(filepath.Dir(project)) == pathIdentity(root) {
			result := partitionProject{Dir: project, WorkTree: tree, ContextDir: tree + ".ctx", StateDir: project}
			return result, checkPartitionContext(result.ContextDir)
		}
	}
	return partitionProject{}, apperr.New(apperr.CodeContextMissing, "程序目录中未找到该解包目录的工程记录。请选回解包时生成的分区目录。", tree)
}

func checkPartitionContext(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return apperr.Wrap(apperr.CodeContextMissing, "找不到工程的分区上下文目录。", dir, err)
	}
	info, err = os.Lstat(filepath.Join(dir, "context.yaml"))
	if err != nil || !info.Mode().IsRegular() {
		return apperr.Wrap(apperr.CodeContextMissing, "找不到工程上下文文件 context.yaml。", dir, err)
	}
	return nil
}

func (p partitionProject) reserveRepackDirs(filesystem string) (dir, reportDir string, err error) {
	out := filepath.Join(p.Dir, "out")
	info, err := os.Lstat(out)
	if os.IsNotExist(err) {
		if err := os.Mkdir(out, 0755); err != nil && !os.IsExist(err) {
			return "", "", err
		}
		info, err = os.Lstat(out)
	}
	if err != nil || !info.IsDir() {
		return "", "", apperr.Wrap(apperr.CodeInvalidPath, "工程 out 路径必须是普通目录。", out, err)
	}
	dir, err = createReadableDir(out, filesystem, "")
	if err != nil || !p.Managed {
		return dir, dir, err
	}
	root := filepath.Join(p.StateDir, "reports")
	if err := os.MkdirAll(root, 0755); err != nil {
		_ = os.Remove(dir)
		return "", "", err
	}
	reportDir, err = createReadableDir(root, filesystem, "")
	if err != nil {
		_ = os.Remove(dir)
		return "", "", err
	}
	return dir, reportDir, nil
}
