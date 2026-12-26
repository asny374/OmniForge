package updater

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

const (
	PhaseDownloaded          = "downloaded"
	PhaseVerified            = "verified"
	PhaseBackedUp            = "backed_up"
	PhaseReplaced            = "replaced"
	PhasePendingConfirm      = "pending_confirm"
	PhaseConfirmed           = "confirmed"
	PhaseRolledBack          = "rolled_back"
	PhaseRollbackAcked       = "rollback_acknowledged"
	PhaseRecovered           = "recovered"

	UpdateStateFileName = "update_state.json"
	UpdateBackupDirName = "update-backup"
	MinPrecheckPkgBytes = 32 << 20 // 32 MiB floor when package size is unknown

	ManualUpdateGuidance = "手动更新方法：先完全退出 OmniForge，将新版压缩包中的 OmniForge.exe 和 plugins/ 覆盖到当前程序目录，保留 OmniForge_Data/ 不要删除或覆盖。"
)

// UpdateState records the persistent phase of an in-place update so crashes, power loss,
// or antivirus locks are detected and safely reconciled on the next launch.
type UpdateState struct {
	Phase           string `json:"phase"`
	FromVersion     string `json:"fromVersion,omitempty"`
	TargetVersion   string `json:"targetVersion,omitempty"`
	TargetTag       string `json:"targetTag,omitempty"`
	InstallDir      string `json:"installDir,omitempty"`
	DataRoot        string `json:"dataRoot,omitempty"`
	StagingDir      string `json:"stagingDir,omitempty"`
	BackupDir       string `json:"backupDir,omitempty"`
	ConfigBackupDir string `json:"configBackupDir,omitempty"`
	UpdatedAt       string `json:"updatedAt"`
	LastError       string `json:"lastError,omitempty"`
}

// RecoveryReport summarizes any startup update confirmation or automatic recovery action.
type RecoveryReport struct {
	Action  string // "" | "confirmed" | "recovered_old" | "rollback_noticed"
	Notice  string
	LogNote string
}

// StateFilePath returns the canonical path to update_state.json inside stagingDir.
func StateFilePath(stagingDir string) string {
	return filepath.Join(stagingDir, UpdateStateFileName)
}

// ConfigBackupPath returns the backup directory inside OmniForge_Data for settings.yaml & schemes/.
func ConfigBackupPath(dataRoot string) string {
	return filepath.Join(dataRoot, UpdateBackupDirName)
}

// WriteUpdateState atomically writes UpdateState to statePath.
func WriteUpdateState(statePath string, st UpdateState) error {
	if strings.TrimSpace(statePath) == "" {
		return nil
	}
	st.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, statePath); err != nil {
		_ = os.Remove(statePath)
		return os.Rename(tmp, statePath)
	}
	return nil
}

// ReadUpdateState reads and parses update_state.json (ignoring optional UTF-8 BOM from PowerShell).
func ReadUpdateState(statePath string) (*UpdateState, error) {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	// Strip UTF-8 BOM if written by PowerShell
	raw = []byte(strings.TrimPrefix(string(raw), "\uFEFF"))
	var st UpdateState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// PrecheckInstallTarget verifies write access to installDir and sufficient free disk space
// (at least 3x package size: downloaded zip + extracted files + old backup) BEFORE downloading.
func PrecheckInstallTarget(installDir, stagingRoot string, packageSizeBytes int64) error {
	inst := sysinfo.ExpandLongPath(strings.TrimSpace(installDir))
	if inst != "" {
		if err := probeWritableDir(inst); err != nil {
			return apperr.Wrap(
				apperr.CodeBlocked,
				fmt.Sprintf("当前程序目录无写入权限（%s），未开始下载。%s", inst, ManualUpdateGuidance),
				inst,
				err,
			)
		}
	}

	unit := packageSizeBytes
	if unit < MinPrecheckPkgBytes {
		unit = MinPrecheckPkgBytes
	}
	needBytes := uint64(unit) * 3

	checkDisk := func(target, label string) error {
		if strings.TrimSpace(target) == "" {
			return nil
		}
		ds, err := sysinfo.QueryDiskSpace(target)
		if err != nil {
			return nil // Do not block if volume query fails on exotic virtual mounts
		}
		if ds.FreeBytes < needBytes {
			deficit := needBytes - ds.FreeBytes
			return apperr.New(
				apperr.CodeInsufficientSpace,
				fmt.Sprintf(
					"%s所在磁盘剩余空间不足（可用 %s，更新需预留约 %s 以容纳下载包、解压产物与旧版备份，还差约 %s），未开始下载。%s",
					label,
					formatMiB(int64(ds.FreeBytes)),
					formatMiB(int64(needBytes)),
					formatMiB(int64(deficit)),
					ManualUpdateGuidance,
				),
				fmt.Sprintf("target=%s free=%d need=%d", target, ds.FreeBytes, needBytes),
			)
		}
		return nil
	}

	if err := checkDisk(stagingRoot, "更新暂存目录"); err != nil {
		return err
	}
	if inst != "" {
		if err := checkDisk(inst, "程序安装目录"); err != nil {
			return err
		}
	}
	return nil
}

// BackupUserConfigAndSchemes copies OmniForge_Data/config/settings.yaml and OmniForge_Data/schemes/
// into OmniForge_Data/update-backup/ so rollbacks restore compatible user configuration.
func BackupUserConfigAndSchemes(dataRoot string) (string, error) {
	backupRoot := ConfigBackupPath(dataRoot)
	_ = os.RemoveAll(backupRoot)
	if err := os.MkdirAll(backupRoot, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建更新前配置备份目录。", backupRoot, err)
	}

	settingsSrc := filepath.Join(dataRoot, "config", "settings.yaml")
	if st, err := os.Stat(settingsSrc); err == nil && !st.IsDir() {
		if err := copyFileAtomic(settingsSrc, filepath.Join(backupRoot, "config", "settings.yaml")); err != nil {
			return "", apperr.Wrap(apperr.CodeStateSaveFailed, "备份 settings.yaml 失败。", settingsSrc, err)
		}
	}

	schemesSrc := filepath.Join(dataRoot, "schemes")
	if st, err := os.Stat(schemesSrc); err == nil && st.IsDir() {
		if err := copyDirRecursive(schemesSrc, filepath.Join(backupRoot, "schemes")); err != nil {
			return "", apperr.Wrap(apperr.CodeStateSaveFailed, "备份方案目录 schemes 失败。", schemesSrc, err)
		}
	}

	return backupRoot, nil
}

// RestoreUserConfigAndSchemes restores settings.yaml and schemes/ from configBackupDir back into dataRoot.
func RestoreUserConfigAndSchemes(dataRoot, configBackupDir string) error {
	if strings.TrimSpace(configBackupDir) == "" {
		configBackupDir = ConfigBackupPath(dataRoot)
	}
	if st, err := os.Stat(configBackupDir); err != nil || !st.IsDir() {
		return nil
	}

	settingsBak := filepath.Join(configBackupDir, "config", "settings.yaml")
	if st, err := os.Stat(settingsBak); err == nil && !st.IsDir() {
		if err := copyFileAtomic(settingsBak, filepath.Join(dataRoot, "config", "settings.yaml")); err != nil {
			return err
		}
	}

	schemesBak := filepath.Join(configBackupDir, "schemes")
	if st, err := os.Stat(schemesBak); err == nil && st.IsDir() {
		schemesDst := filepath.Join(dataRoot, "schemes")
		_ = os.RemoveAll(schemesDst)
		if err := copyDirRecursive(schemesBak, schemesDst); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileOnStartup runs both startup recovery and immediate confirmation in one call.
// Production desktop boot splits these into RecoverInterruptedOnStartup (before loading settings.yaml)
// and ConfirmUpdateIfReady (inside Service.Startup after Wails WebView2 is ready).
func ReconcileOnStartup(installDir, dataRoot, currentVersion string) (RecoveryReport, error) {
	rep, err := RecoverInterruptedOnStartup(installDir, dataRoot, currentVersion)
	if rep.Action != "" || err != nil {
		return rep, err
	}
	return ConfirmUpdateIfReady(installDir, dataRoot, currentVersion)
}

// RecoverInterruptedOnStartup runs BEFORE loading settings.yaml to:
//  1. Recover from an interrupted mid-swap (backed_up / replaced) or failed boot (pending_confirm
//     running an older version) by restoring a complete, consistent old version (exe + plugins +
//     settings.yaml + schemes/).
//  2. Surface a one-time UI notice when a previous update automatically rolled back.
//
// It intentionally does NOT confirm a successful update yet so backups stay intact if GUI startup fails.
func RecoverInterruptedOnStartup(installDir, dataRoot, currentVersion string) (RecoveryReport, error) {
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	statePath := StateFilePath(stagingDir)
	inst := sysinfo.ExpandLongPath(strings.TrimSpace(installDir))
	if inst != "" {
		// Clean up any renamed running-exe artifact left by a prior Windows crash recovery.
		_ = os.Remove(filepath.Join(inst, "OmniForge.exe.broken"))
	}

	st, err := ReadUpdateState(statePath)
	if err != nil || st == nil {
		return RecoveryReport{}, nil
	}
	if inst == "" {
		inst = sysinfo.ExpandLongPath(strings.TrimSpace(st.InstallDir))
	}
	curNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"), "V")
	targetNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(st.TargetVersion), "v"), "V")
	cfgBackup := st.ConfigBackupDir
	if strings.TrimSpace(cfgBackup) == "" {
		cfgBackup = ConfigBackupPath(dataRoot)
	}

	switch st.Phase {
	case PhaseConfirmed, PhaseRollbackAcked, PhaseRecovered, PhaseDownloaded, PhaseVerified, "":
		return RecoveryReport{}, nil

	case PhasePendingConfirm:
		if versionMatchesOrExceeds(curNorm, targetNorm) {
			// Wait for ConfirmUpdateIfReady once Wails WebView2 window has started cleanly.
			return RecoveryReport{}, nil
		}
		// Running old version while state is still pending_confirm -> ensure complete old version + config restored.
		swappedRunning, restoreErr := restoreOldBinariesAndConfig(inst, dataRoot, st.BackupDir, cfgBackup)
		st.Phase = PhaseRecovered
		if restoreErr != nil {
			st.LastError = restoreErr.Error()
		}
		_ = WriteUpdateState(statePath, *st)
		notice := "检测到上次更新未能正常完成启动，已自动恢复为完整旧版本及原有配置与方案，请检查日志后重试或手动更新。"
		if swappedRunning {
			notice = "检测到上次更新未能正常完成启动，已自动还原旧版主程序与插件，请关闭后重新打开 OmniForge 使旧版主程序生效。"
		}
		return RecoveryReport{
			Action:  "recovered_old",
			Notice:  notice,
			LogNote: fmt.Sprintf("recovered pending_confirm mismatch cur=%s target=%s swappedRunning=%v err=%v", curNorm, targetNorm, swappedRunning, restoreErr),
		}, restoreErr

	case PhaseBackedUp, PhaseReplaced:
		// Power loss / process killed mid-swap! Reconcile strictly so new exe + old plugins never coexist.
		origPhase := st.Phase
		swappedRunning, restoreErr := restoreOldBinariesAndConfig(inst, dataRoot, st.BackupDir, cfgBackup)
		st.Phase = PhaseRecovered
		if restoreErr != nil {
			st.LastError = restoreErr.Error()
		}
		_ = WriteUpdateState(statePath, *st)
		notice := "检测到上次更新过程被意外中断（可能断电或强制结束），已自动恢复为完整旧版本及原有配置，不会出现新旧文件混用状态。"
		if swappedRunning {
			notice = "检测到上次更新过程被意外中断，已将磁盘上的主程序、插件与配置全部还原为旧版本，请退出并重新打开 OmniForge 以运行完整旧版。"
		}
		return RecoveryReport{
			Action:  "recovered_old",
			Notice:  notice,
			LogNote: fmt.Sprintf("recovered interrupted phase=%s installDir=%s swappedRunning=%v err=%v", origPhase, inst, swappedRunning, restoreErr),
		}, restoreErr

	case PhaseRolledBack:
		reason := strings.TrimSpace(st.LastError)
		st.Phase = PhaseRollbackAcked
		_ = WriteUpdateState(statePath, *st)
		// Ensure config backup is restored if not already.
		_ = RestoreUserConfigAndSchemes(dataRoot, cfgBackup)
		notice := "上次更新未能完成，已自动回滚到旧版本并恢复配置与方案。"
		if reason != "" {
			notice = fmt.Sprintf("上次更新未能完成，已自动回滚到旧版本并恢复配置与方案（原因：%s）。", reason)
		}
		return RecoveryReport{
			Action:  "rollback_noticed",
			Notice:  notice,
			LogNote: fmt.Sprintf("acknowledged rollback reason=%q", reason),
		}, nil
	}

	return RecoveryReport{}, nil
}

// ConfirmUpdateIfReady marks a pending_confirm update as confirmed and removes old backups/.old
// files ONLY after the desktop shell (WebView2) has initialized cleanly.
func ConfirmUpdateIfReady(installDir, dataRoot, currentVersion string) (RecoveryReport, error) {
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	statePath := StateFilePath(stagingDir)
	st, err := ReadUpdateState(statePath)
	if err != nil || st == nil || st.Phase != PhasePendingConfirm {
		return RecoveryReport{}, nil
	}

	inst := sysinfo.ExpandLongPath(strings.TrimSpace(installDir))
	if inst == "" {
		inst = sysinfo.ExpandLongPath(strings.TrimSpace(st.InstallDir))
	}
	curNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"), "V")
	targetNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(st.TargetVersion), "v"), "V")
	cfgBackup := st.ConfigBackupDir
	if strings.TrimSpace(cfgBackup) == "" {
		cfgBackup = ConfigBackupPath(dataRoot)
	}

	if !versionMatchesOrExceeds(curNorm, targetNorm) {
		return RecoveryReport{}, nil
	}
	st.Phase = PhaseConfirmed
	st.LastError = ""
	_ = WriteUpdateState(statePath, *st)
	cleanupAfterConfirmedUpdate(inst, stagingDir, st.BackupDir, cfgBackup)
	tag := st.TargetTag
	if tag == "" && targetNorm != "" {
		tag = "v" + targetNorm
	}
	return RecoveryReport{
		Action:  "confirmed",
		Notice:  fmt.Sprintf("已成功更新到 OmniForge %s，原有配置、工程与 OmniForge_Data 已完整保留。", tag),
		LogNote: fmt.Sprintf("update confirmed target=%s cleaned_old_backups=true", tag),
	}, nil
}

func versionMatchesOrExceeds(curNorm, targetNorm string) bool {
	if targetNorm == "" {
		return false
	}
	if strings.EqualFold(curNorm, targetNorm) {
		return true
	}
	c, e := CompareVersions(curNorm, targetNorm)
	return e == nil && c >= 0
}

func cleanupAfterConfirmedUpdate(installDir, stagingDir, backupDir, configBackupDir string) {
	if installDir != "" {
		_ = os.Remove(filepath.Join(installDir, "OmniForge.exe.old"))
		_ = os.RemoveAll(filepath.Join(installDir, "plugins.old"))
		_ = os.RemoveAll(filepath.Join(installDir, "plugins.updating"))
		_ = os.RemoveAll(filepath.Join(installDir, "plugins.previous"))
	}
	if stagingDir != "" {
		_ = os.Remove(filepath.Join(stagingDir, "package.zip"))
		_ = os.RemoveAll(filepath.Join(stagingDir, "extracted"))
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	if configBackupDir != "" {
		_ = os.RemoveAll(configBackupDir)
	}
}

func restoreOldBinariesAndConfig(installDir, dataRoot, backupDir, configBackupDir string) (swappedRunning bool, firstErr error) {
	recordErr := func(e error) {
		if e != nil && firstErr == nil {
			firstErr = e
		}
	}

	if installDir != "" {
		// Restore plugins/ first (always safe even while current exe runs)
		pluginsDst := filepath.Join(installDir, "plugins")
		pluginsOld := filepath.Join(installDir, "plugins.old")
		pluginsBak := ""
		if backupDir != "" {
			pluginsBak = filepath.Join(backupDir, "plugins")
		}
		if st, err := os.Stat(pluginsOld); err == nil && st.IsDir() {
			_ = os.RemoveAll(pluginsDst)
			if err := os.Rename(pluginsOld, pluginsDst); err != nil {
				recordErr(copyDirRecursive(pluginsOld, pluginsDst))
			}
		} else if pluginsBak != "" {
			if st, err := os.Stat(pluginsBak); err == nil && st.IsDir() {
				_ = os.RemoveAll(pluginsDst)
				recordErr(copyDirRecursive(pluginsBak, pluginsDst))
			}
		}
		_ = os.RemoveAll(filepath.Join(installDir, "plugins.updating"))

		// Restore OmniForge.exe. If exeDst is currently running on Windows, NTFS allows renaming
		// the running exe aside to .broken so the old binary can be placed back into OmniForge.exe.
		exeDst := filepath.Join(installDir, "OmniForge.exe")
		exeOld := filepath.Join(installDir, "OmniForge.exe.old")
		exeBak := ""
		if backupDir != "" {
			exeBak = filepath.Join(backupDir, "OmniForge.exe")
		}
		restoreExe := func(src string, removeSrc bool) {
			if err := copyFileAtomic(src, exeDst); err == nil {
				if removeSrc {
					_ = os.Remove(src)
				}
				return
			}
			// Direct overwrite failed (likely currently running on Windows) -> rename running exe aside.
			brokenPath := exeDst + ".broken"
			_ = os.Remove(brokenPath)
			if renErr := os.Rename(exeDst, brokenPath); renErr == nil {
				if cpErr := copyFileAtomic(src, exeDst); cpErr == nil {
					swappedRunning = true
					if removeSrc {
						_ = os.Remove(src)
					}
					return
				} else {
					// Put original exe back so installDir is never left without OmniForge.exe.
					_ = os.Rename(brokenPath, exeDst)
					recordErr(cpErr)
				}
			} else {
				recordErr(renErr)
			}
		}
		if st, err := os.Stat(exeOld); err == nil && !st.IsDir() {
			restoreExe(exeOld, true)
		} else if exeBak != "" {
			if st, err := os.Stat(exeBak); err == nil && !st.IsDir() {
				restoreExe(exeBak, false)
			}
		}
	}

	recordErr(RestoreUserConfigAndSchemes(dataRoot, configBackupDir))
	return swappedRunning, firstErr
}

func copyFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

func copyDirRecursive(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFileAtomic(p, target)
	})
}
