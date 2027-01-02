package settings

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

const (
	MigrationPackFormat      = "omniforge-migration-pack"
	maxMigrationFileBytes    = 1 << 20  // 1 MiB per file
	maxMigrationTotalBytes   = 16 << 20 // 16 MiB total
	maxMigrationEntriesCount = 500
)

// MigrationManifest is written into manifest.json inside every exported migration zip.
type MigrationManifest struct {
	Format         string `json:"format"`
	SchemaVersion  int    `json:"schemaVersion"`
	ExportedAt     string `json:"exportedAt"`
	SourceDataRoot string `json:"sourceDataRoot"`
	SchemeCount    int    `json:"schemeCount"`
	RecipeCount    int    `json:"recipeCount"`
}

// MigrationExportResult summarizes a completed settings/schemes/recipes migration zip export.
type MigrationExportResult struct {
	ZipPath          string `json:"zipPath"`
	SettingsIncluded bool   `json:"settingsIncluded"`
	SchemeCount      int    `json:"schemeCount"`
	RecipeCount      int    `json:"recipeCount"`
	ExportedAt       string `json:"exportedAt"`
}

// MigrationImportResult summarizes a completed migration zip import.
type MigrationImportResult struct {
	ZipPath          string   `json:"zipPath"`
	BackupDir        string   `json:"backupDir,omitempty"`
	SettingsImported bool     `json:"settingsImported"`
	SchemeCount      int      `json:"schemeCount"`
	RecipeCount      int      `json:"recipeCount"`
	RelocatedFields  []string `json:"relocatedFields,omitempty"`
	MissingPaths     []string `json:"missingPaths,omitempty"`
	ImportedAt       string   `json:"importedAt"`
}

// ExportMigrationPack bundles settings.yaml, user schemes (schemes/user/*.yaml), and
// recipes (recipes/*.yaml) into a portable zip archive.
func ExportMigrationPack(destZipPath, dataRoot, settingsPath, schemesUserDir, recipesDir string) (MigrationExportResult, error) {
	dest := strings.TrimSpace(destZipPath)
	if dest == "" {
		return MigrationExportResult{}, apperr.New(apperr.CodeInvalidPath, "迁移包导出路径不能为空。", "")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建迁移包目标目录。", dest, err)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(dest), ".omniforge-migration-*.zip.tmp")
	if err != nil {
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建迁移包临时文件。", dest, err)
	}
	tmpPath := tmpFile.Name()
	f := tmpFile
	zw := zip.NewWriter(f)
	cleanupTmp := func() {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}

	addFile := func(zipName string, data []byte) error {
		w, err := zw.Create(zipName)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}

	settingsIncluded := false
	if raw, err := os.ReadFile(settingsPath); err == nil && len(raw) > 0 {
		if err := addFile("config/settings.yaml", raw); err != nil {
			cleanupTmp()
			return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入 settings.yaml 到迁移包失败。", settingsPath, err)
		}
		settingsIncluded = true
	}

	schemeCount := 0
	if entries, err := os.ReadDir(schemesUserDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			lower := strings.ToLower(de.Name())
			if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(schemesUserDir, de.Name()))
			if rErr != nil || len(raw) > maxMigrationFileBytes {
				continue
			}
			if err := addFile("schemes/user/"+de.Name(), raw); err != nil {
				cleanupTmp()
				return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入用户方案到迁移包失败。", de.Name(), err)
			}
			schemeCount++
		}
	}

	recipeCount := 0
	if entries, err := os.ReadDir(recipesDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			lower := strings.ToLower(de.Name())
			if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(recipesDir, de.Name()))
			if rErr != nil || len(raw) > maxMigrationFileBytes {
				continue
			}
			if err := addFile("recipes/"+de.Name(), raw); err != nil {
				cleanupTmp()
				return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入修改配方到迁移包失败。", de.Name(), err)
			}
			recipeCount++
		}
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	manifest := MigrationManifest{
		Format:         MigrationPackFormat,
		SchemaVersion:  CurrentSchemaVersion,
		ExportedAt:     now,
		SourceDataRoot: filepath.Base(sysinfo.ExpandLongPath(dataRoot)),
		SchemeCount:    schemeCount,
		RecipeCount:    recipeCount,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		cleanupTmp()
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化迁移包清单失败。", "", err)
	}
	if err := addFile("manifest.json", manifestBytes); err != nil {
		cleanupTmp()
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入迁移包清单失败。", "", err)
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "封装迁移包 zip 失败。", dest, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "关闭迁移包文件失败。", dest, err)
	}
	if err := replaceFileAtomic(tmpPath, dest); err != nil {
		return MigrationExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "保存迁移包到目标位置失败。", dest, err)
	}

	return MigrationExportResult{
		ZipPath:          dest,
		SettingsIncluded: settingsIncluded,
		SchemeCount:      schemeCount,
		RecipeCount:      recipeCount,
		ExportedAt:       now,
	}, nil
}

// ImportMigrationPack validates a migration zip, backs up existing overwritten files into
// <dataRoot>/migration-backup-<timestamp>/, relocates settings paths belonging to an older
// OmniForge_Data onto dataRoot, and writes settings, schemes, and recipes atomically.
func ImportMigrationPack(
	srcZipPath, dataRoot, settingsPath, schemesUserDir, recipesDir string,
	validateScheme func([]byte) error,
	validateRecipe func([]byte) error,
) (MigrationImportResult, error) {
	zr, err := zip.OpenReader(srcZipPath)
	if err != nil {
		return MigrationImportResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开迁移包 zip 文件。", srcZipPath, err)
	}
	defer zr.Close()

	if len(zr.File) > maxMigrationEntriesCount {
		return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含过多条目，结构异常。", srcZipPath)
	}

	var (
		hasManifest   bool
		hasSettings   bool
		manifest      MigrationManifest
		settingsBytes []byte
		schemes       = make(map[string][]byte)
		schemesNorm   = make(map[string]string)
		schemesStem   = make(map[string]string)
		recipes       = make(map[string][]byte)
		recipesNorm   = make(map[string]string)
		recipesStem   = make(map[string]string)
		totalRead     int64
	)

	for _, zf := range zr.File {
		norm := strings.TrimPrefix(strings.ReplaceAll(zf.Name, "\\", "/"), "./")
		if norm == "" || norm == "." || zf.FileInfo().IsDir() {
			continue
		}
		if strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含非法绝对路径条目。", zf.Name)
		}
		cleaned := path.Clean(norm)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含路径穿越条目，已中止导入。", zf.Name)
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含不允许的符号链接，已中止导入。", zf.Name)
		}

		rc, err := zf.Open()
		if err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取迁移包条目失败。", zf.Name, err)
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, maxMigrationFileBytes+1))
		_ = rc.Close()
		if rErr != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取迁移包内容失败。", zf.Name, rErr)
		}
		if len(data) > maxMigrationFileBytes {
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包中 %s 体积超过 1 MiB 限制。", cleaned), zf.Name)
		}
		totalRead += int64(len(data))
		if totalRead > maxMigrationTotalBytes {
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包总大小超出安全限制。", srcZipPath)
		}

		switch {
		case cleaned == "manifest.json":
			if hasManifest {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含重复的 manifest.json 条目，已中止导入。", srcZipPath)
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				return MigrationImportResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "迁移包 manifest.json 格式无效。", srcZipPath, err)
			}
			hasManifest = true
		case cleaned == "config/settings.yaml":
			if hasSettings {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, "迁移包包含重复的 config/settings.yaml 条目，已中止导入。", srcZipPath)
			}
			hasSettings = true
			settingsBytes = data
		case strings.HasPrefix(cleaned, "schemes/user/"):
			base := path.Base(cleaned)
			if path.Dir(cleaned) != "schemes/user" || (!strings.HasSuffix(strings.ToLower(base), ".yaml") && !strings.HasSuffix(strings.ToLower(base), ".yml")) {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含非法方案文件路径：%s", cleaned), zf.Name)
			}
			normKey, kErr := normalizeWindowsFileKey(base)
			if kErr != nil {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包方案文件名 %q 在 Windows 下不合法：%s", base, kErr.Error()), zf.Name)
			}
			if prev, dup := schemesNorm[normKey]; dup {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含 Windows 大小写/别名冲突的方案文件：%q 与 %q。", prev, base), zf.Name)
			}
			stem := strings.TrimSuffix(normKey, path.Ext(normKey))
			if prev, dup := schemesStem[stem]; dup {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含同 ID 不同扩展名冲突的方案文件：%q 与 %q。", prev, base), zf.Name)
			}
			if !validMigrationSchemeStem(strings.TrimSuffix(base, path.Ext(base))) {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包方案 ID %q 包含非法字符。", strings.TrimSuffix(base, path.Ext(base))), zf.Name)
			}
			schemesNorm[normKey] = base
			schemesStem[stem] = base
			schemes[base] = data
		case strings.HasPrefix(cleaned, "recipes/"):
			base := path.Base(cleaned)
			if path.Dir(cleaned) != "recipes" || (!strings.HasSuffix(strings.ToLower(base), ".yaml") && !strings.HasSuffix(strings.ToLower(base), ".yml")) {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含非法配方文件路径：%s", cleaned), zf.Name)
			}
			normKey, kErr := normalizeWindowsFileKey(base)
			if kErr != nil {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包配方文件名 %q 在 Windows 下不合法：%s", base, kErr.Error()), zf.Name)
			}
			if prev, dup := recipesNorm[normKey]; dup {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含 Windows 大小写/别名冲突的配方文件：%q 与 %q。", prev, base), zf.Name)
			}
			stem := strings.TrimSuffix(normKey, path.Ext(normKey))
			if prev, dup := recipesStem[stem]; dup {
				return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含同 ID 不同扩展名冲突的配方文件：%q 与 %q。", prev, base), zf.Name)
			}
			recipesNorm[normKey] = base
			recipesStem[stem] = base
			recipes[base] = data
		default:
			return MigrationImportResult{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("迁移包包含非预期条目 %q，已中止导入。", cleaned), zf.Name)
		}
	}

	if !hasManifest || manifest.Format != MigrationPackFormat {
		return MigrationImportResult{}, apperr.New(apperr.CodeUnsupportedFormat, "该 zip 不是有效的 OmniForge 配置迁移包（缺少或无效的 manifest.json）。", srcZipPath)
	}
	if manifest.SchemaVersion > CurrentSchemaVersion || manifest.SchemaVersion < 1 {
		return MigrationImportResult{}, apperr.New(apperr.CodeSchemaIncompatible, fmt.Sprintf("迁移包版本 (%d) 与当前程序不兼容。", manifest.SchemaVersion), srcZipPath)
	}

	// Validate ALL payloads before touching disk!
	var parsedSettings *GlobalSettings
	var relocatedFields []string
	var missingPaths []string
	if len(settingsBytes) > 0 {
		s := GlobalSettings{
			RepackDefaults: RepackDefaults{
				VerifyAfterRepack: true,
			},
			Updates: UpdatesConfig{
				CheckOnStartup:         true,
				AutoPromptOnNewVersion: true,
				PeriodicCheckHours:     6,
			},
			Behavior: DefaultBehaviorConfig(),
		}
		if err := yaml.Unmarshal(settingsBytes, &s); err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeConfigParseFailed, "迁移包中的 settings.yaml 格式无效，已中止导入。", srcZipPath, err)
		}
		if err := ValidateAndNormalize(&s, dataRoot); err != nil {
			return MigrationImportResult{}, err
		}
		// Relocate any paths anchored in source OmniForge_Data onto local dataRoot (external paths untouched).
		relocatedFields = RelocateMovedDataPaths(&s, dataRoot, false)
		// Check if any external custom path does not exist on this machine so UI can alert the user.
		for _, chk := range []struct {
			label string
			path  string
		}{
			{"工程目录", s.Paths.ProjectsDir},
			{"日志目录", s.Logging.LogDir},
			{"工具目录", s.Paths.ToolsWorkDir},
			{"magiskboot 路径", s.Paths.MagiskbootPath},
			{"aapt2 路径", s.Paths.Aapt2Path},
			{"apksigner 路径", s.Paths.ApksignerPath},
			{"zipalign 路径", s.Paths.ZipalignPath},
			{"secilc 路径", s.Paths.SecilcPath},
		} {
			p := strings.TrimSpace(chk.path)
			if p == "" {
				continue
			}
			if _, ok := relocateIfInsideOtherDataDir(p, dataRoot); ok {
				continue
			}
			// Paths inside current dataRoot will be created automatically; warn only for missing external paths.
			curBase := sysinfo.ExpandLongPath(filepath.Clean(dataRoot))
			pClean := sysinfo.ExpandLongPath(filepath.Clean(p))
			if strings.HasPrefix(strings.ToLower(pClean), strings.ToLower(curBase)+string(filepath.Separator)) ||
				strings.EqualFold(pClean, curBase) {
				continue
			}
			if _, statErr := os.Stat(pClean); os.IsNotExist(statErr) {
				missingPaths = append(missingPaths, fmt.Sprintf("%s (%s)", chk.label, pClean))
			}
		}
		parsedSettings = &s
	}
	for name, raw := range schemes {
		if validateScheme != nil {
			if err := validateScheme(raw); err != nil {
				return MigrationImportResult{}, apperr.Wrap(apperr.CodeConfigParseFailed, fmt.Sprintf("迁移包中的方案文件 %s 校验失败，已中止导入。", name), name, err)
			}
		}
	}
	for name, raw := range recipes {
		if validateRecipe != nil {
			if err := validateRecipe(raw); err != nil {
				return MigrationImportResult{}, apperr.Wrap(apperr.CodeConfigParseFailed, fmt.Sprintf("迁移包中的配方文件 %s 校验失败，已中止导入。", name), name, err)
			}
		}
	}

	// Backup any existing files that will be overwritten (atomically reserving backupRoot on first backup)
	ts := time.Now().Format("20060102-150405")
	backupRoot := ""
	backupCreated := false
	backupFile := func(src, relDst string) error {
		if st, err := os.Stat(src); err != nil || st.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if backupRoot == "" {
			reserved, _, rErr := sysinfo.ReserveUniqueDir(filepath.Join(dataRoot, "migration-backup-"+ts))
			if rErr != nil {
				return rErr
			}
			backupRoot = reserved
		}
		dst := filepath.Join(backupRoot, relDst)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			return err
		}
		backupCreated = true
		return nil
	}

	if parsedSettings != nil {
		if err := backupFile(settingsPath, filepath.Join("config", "settings.yaml")); err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "备份现有 settings.yaml 失败。", settingsPath, err)
		}
	}
	for name := range schemes {
		if err := backupFile(filepath.Join(schemesUserDir, name), filepath.Join("schemes", "user", name)); err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "备份现有同名方案失败。", name, err)
		}
	}
	for name := range recipes {
		if err := backupFile(filepath.Join(recipesDir, name), filepath.Join("recipes", name)); err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "备份现有同名配方失败。", name, err)
		}
	}

	// Write imported files atomically with full rollback on mid-import failure (BUG-007 / BUG-025)
	writeAtomic := func(dst string, data []byte) error {
		dir := filepath.Dir(dst)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		tmpFile, err := os.CreateTemp(dir, ".omniforge-mig-*.tmp")
		if err != nil {
			return err
		}
		tmp := tmpFile.Name()
		if _, wErr := tmpFile.Write(data); wErr != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmp)
			return wErr
		}
		if sErr := tmpFile.Sync(); sErr != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmp)
			return sErr
		}
		if cErr := tmpFile.Close(); cErr != nil {
			_ = os.Remove(tmp)
			return cErr
		}
		return replaceFileAtomic(tmp, dst)
	}

	type writtenOp struct {
		dst       string
		backupRel string
	}
	var written []writtenOp
	rollbackWritten := func() {
		for i := len(written) - 1; i >= 0; i-- {
			w := written[i]
			if backupCreated && w.backupRel != "" {
				bakPath := filepath.Join(backupRoot, w.backupRel)
				if orig, err := os.ReadFile(bakPath); err == nil {
					_ = writeAtomic(w.dst, orig)
					continue
				}
			}
			_ = os.Remove(w.dst)
		}
	}

	if parsedSettings != nil {
		rawOut, err := yaml.Marshal(parsedSettings)
		if err != nil {
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化导入的设置文件失败。", "", err)
		}
		header := "# OmniForge 全局设置文件 (人类可读 YAML，支持手动查看与备份)\n"
		if err := writeAtomic(settingsPath, append([]byte(header), rawOut...)); err != nil {
			rollbackWritten()
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入导入的 settings.yaml 失败。", settingsPath, err)
		}
		written = append(written, writtenOp{dst: settingsPath, backupRel: filepath.Join("config", "settings.yaml")})
	}
	for name, raw := range schemes {
		dst := filepath.Join(schemesUserDir, name)
		if err := writeAtomic(dst, raw); err != nil {
			rollbackWritten()
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("写入导入方案 %s 失败（已回滚之前写入的条目）。", name), name, err)
		}
		written = append(written, writtenOp{dst: dst, backupRel: filepath.Join("schemes", "user", name)})
	}
	for name, raw := range recipes {
		dst := filepath.Join(recipesDir, name)
		if err := writeAtomic(dst, raw); err != nil {
			rollbackWritten()
			return MigrationImportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("写入导入配方 %s 失败（已回滚之前写入的条目）。", name), name, err)
		}
		written = append(written, writtenOp{dst: dst, backupRel: filepath.Join("recipes", name)})
	}

	resBackup := ""
	if backupCreated {
		resBackup = backupRoot
	}
	return MigrationImportResult{
		ZipPath:          srcZipPath,
		BackupDir:        resBackup,
		SettingsImported: parsedSettings != nil,
		SchemeCount:      len(schemes),
		RecipeCount:      len(recipes),
		RelocatedFields:  relocatedFields,
		MissingPaths:     missingPaths,
		ImportedAt:       time.Now().Format("2006-01-02 15:04:05"),
	}, nil
}

var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

var migrationSchemeStemRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func validMigrationSchemeStem(stem string) bool {
	return migrationSchemeStemRe.MatchString(stem)
}

func normalizeWindowsFileKey(name string) (string, error) {
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("文件名为空或为相对路径")
	}
	if strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return "", fmt.Errorf("文件名不能以空格或句点结尾")
	}
	if strings.ContainsAny(name, "<>:\"/\\|?*") {
		return "", fmt.Errorf("文件名包含 Windows 禁止字符")
	}
	lower := strings.ToLower(name)
	stem := lower
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if windowsReservedNames[stem] {
		return "", fmt.Errorf("文件名 %q 为 Windows 保留设备名", name)
	}
	return lower, nil
}

// replaceFileAtomic moves tmpPath onto dst safely. If dst already exists and direct os.Rename
// fails (e.g. on Windows), dst is moved to a temporary backup first and restored on commit failure.
func replaceFileAtomic(tmpPath, dst string) error {
	if err := os.Rename(tmpPath, dst); err == nil {
		return nil
	}
	bak := fmt.Sprintf("%s.swapbak-%d", dst, time.Now().UnixNano())
	movedExisting := false
	if _, statErr := os.Stat(dst); statErr == nil {
		if mvErr := os.Rename(dst, bak); mvErr != nil {
			_ = os.Remove(tmpPath)
			return mvErr
		}
		movedExisting = true
	}
	if err2 := os.Rename(tmpPath, dst); err2 != nil {
		if movedExisting {
			_ = os.Rename(bak, dst)
		}
		_ = os.Remove(tmpPath)
		return err2
	}
	if movedExisting {
		_ = os.Remove(bak)
	}
	return nil
}
