package updater

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// ApplyPlan describes a validated in-place update operation that replaces ONLY
// OmniForge.exe and bundled plugins/ in InstallDir via .old rename, backs up
// settings.yaml & schemes/ to OmniForge_Data/update-backup/, records state transitions,
// and rolls back automatically on lock/antivirus error or immediate launch crash.
type ApplyPlan struct {
	InstallDir      string
	DataRoot        string
	StagingDir      string
	ExtractDir      string
	BackupDir       string
	ConfigBackupDir string
	StatePath       string
	ScriptPath      string
	ManifestPath    string
	LogPath         string
	ExeName         string
	FromVersion     string
	TargetVersion   string
	TargetTag       string
	TargetPID       int
	SkipRelaunch    bool // For automated tests
	ConfirmWaitSec  int  // Seconds to watch new exe for immediate crash before exiting helper
}

type applyManifest struct {
	InstallDir      string `json:"installDir"`
	DataRoot        string `json:"dataRoot"`
	ExtractDir      string `json:"extractDir"`
	BackupDir       string `json:"backupDir"`
	ConfigBackupDir string `json:"configBackupDir"`
	StagingDir      string `json:"stagingDir"`
	StatePath       string `json:"statePath"`
	LogPath         string `json:"logPath"`
	ExeName         string `json:"exeName"`
	FromVersion     string `json:"fromVersion"`
	TargetVersion   string `json:"targetVersion"`
	TargetTag       string `json:"targetTag"`
	TargetPID       int    `json:"targetPid"`
	SkipRelaunch    bool   `json:"skipRelaunch"`
	ConfirmWaitSec  int    `json:"confirmWaitSec"`
}

// PrepareApplyPlan validates permissions, checks for conflicting running processes in installDir,
// backs up settings.yaml & schemes/ to OmniForge_Data/update-backup/, and writes the UTF-8 manifest
// and UTF-8-BOM PowerShell helper script.
func PrepareApplyPlan(installDir, dataRoot string, staged *StagedUpdate, fromVersion string, targetPID int, skipRelaunch bool) (ApplyPlan, error) {
	if staged == nil {
		return ApplyPlan{}, apperr.New(apperr.CodeContextMissing, "尚未下载并校验更新包，请先点击下载更新。", "staged is nil")
	}
	inst := sysinfo.ExpandLongPath(strings.TrimSpace(installDir))
	if inst == "" {
		return ApplyPlan{}, apperr.New(apperr.CodeInvalidPath, "无法确定当前程序安装目录。", "empty installDir")
	}
	normDataRoot := sysinfo.ExpandLongPath(strings.TrimSpace(dataRoot))
	extractDir := sysinfo.ExpandLongPath(strings.TrimSpace(staged.ExtractDir))
	stagingDir := sysinfo.ExpandLongPath(strings.TrimSpace(staged.StagingDir))
	exeName := "OmniForge.exe"

	stagedExe := filepath.Join(extractDir, exeName)
	stInfo, err := os.Stat(stagedExe)
	if err != nil || stInfo.IsDir() || stInfo.Size() == 0 {
		return ApplyPlan{}, apperr.New(apperr.CodeFileNotFound, "暂存更新包已失效或缺少 OmniForge.exe，请重新下载更新。", stagedExe)
	}
	if _, err := os.Stat(filepath.Join(extractDir, "OmniForge_Data")); err == nil {
		return ApplyPlan{}, apperr.New(apperr.CodeBlocked, "检测到更新包异常包含 OmniForge_Data，为保护用户数据已中止更新。", extractDir)
	}

	// Ensure no other OmniForge instance or bundled plugin process is occupying files in installDir.
	if targetPID > 0 {
		if running, procErr := sysinfo.FindRunningProcessesInDir(inst, targetPID); procErr == nil && len(running) > 0 {
			return ApplyPlan{}, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("检测到程序目录中仍有其他进程在运行（%s），请先关闭其他窗口或等待插件任务结束后再更新。", strings.Join(running, "、")),
				strings.Join(running, ","),
			)
		}
	}

	// Verify write permission & disk space before starting replacement.
	if err := PrecheckInstallTarget(inst, stagingDir, 0); err != nil {
		return ApplyPlan{}, err
	}

	// Back up settings.yaml and schemes/ into OmniForge_Data/update-backup/ for rollback compatibility.
	configBackupDir := ""
	if normDataRoot != "" {
		cb, bErr := BackupUserConfigAndSchemes(normDataRoot)
		if bErr != nil {
			return ApplyPlan{}, bErr
		}
		configBackupDir = cb
	}

	backupDir := filepath.Join(stagingDir, "backup")
	logPath := filepath.Join(stagingDir, "apply.log")
	statePath := StateFilePath(stagingDir)
	manifestPath := filepath.Join(stagingDir, "apply_manifest.json")
	scriptPath := filepath.Join(stagingDir, "apply_update.ps1")

	confirmWait := 8
	if skipRelaunch {
		confirmWait = 0
	}

	manifest := applyManifest{
		InstallDir:      inst,
		DataRoot:        normDataRoot,
		ExtractDir:      extractDir,
		BackupDir:       backupDir,
		ConfigBackupDir: configBackupDir,
		StagingDir:      stagingDir,
		StatePath:       statePath,
		LogPath:         logPath,
		ExeName:         exeName,
		FromVersion:     strings.TrimSpace(fromVersion),
		TargetVersion:   strings.TrimSpace(staged.Version),
		TargetTag:       strings.TrimSpace(staged.Tag),
		TargetPID:       targetPID,
		SkipRelaunch:    skipRelaunch,
		ConfirmWaitSec:  confirmWait,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化更新清单失败。", manifestPath, err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入更新清单失败。", manifestPath, err)
	}

	bom := []byte{0xEF, 0xBB, 0xBF}
	scriptContent := append(bom, []byte(inPlaceApplyPowerShellScript)...)
	if err := os.WriteFile(scriptPath, scriptContent, 0o644); err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入更新辅助脚本失败。", scriptPath, err)
	}

	return ApplyPlan{
		InstallDir:      inst,
		DataRoot:        normDataRoot,
		StagingDir:      stagingDir,
		ExtractDir:      extractDir,
		BackupDir:       backupDir,
		ConfigBackupDir: configBackupDir,
		StatePath:       statePath,
		ScriptPath:      scriptPath,
		ManifestPath:    manifestPath,
		LogPath:         logPath,
		ExeName:         exeName,
		FromVersion:     manifest.FromVersion,
		TargetVersion:   manifest.TargetVersion,
		TargetTag:       manifest.TargetTag,
		TargetPID:       targetPID,
		SkipRelaunch:    skipRelaunch,
		ConfirmWaitSec:  confirmWait,
	}, nil
}

func probeWritableDir(dir string) error {
	probe, err := os.CreateTemp(dir, ".omniforge-write-probe-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// inPlaceApplyPowerShellScript replaces ONLY OmniForge.exe and bundled plugins/ via .old rename,
// writes update_state.json transitions, retries finitely on antivirus/file locks, preserves backups
// until the new version confirms startup, and rolls back binaries + settings/schemes on error or crash.
const inPlaceApplyPowerShellScript = `param(
    [Parameter(Mandatory = $true)]
    [string]$ManifestPath
)

$ErrorActionPreference = "Stop"

$rawJson = [System.IO.File]::ReadAllText($ManifestPath, [System.Text.Encoding]::UTF8)
$cfg = $rawJson | ConvertFrom-Json

$InstallDir      = [string]$cfg.installDir
$DataRoot        = [string]$cfg.dataRoot
$ExtractDir      = [string]$cfg.extractDir
$BackupDir       = [string]$cfg.backupDir
$ConfigBackupDir = [string]$cfg.configBackupDir
$StagingDir      = [string]$cfg.stagingDir
$StatePath       = [string]$cfg.statePath
$LogPath         = [string]$cfg.logPath
$ExeName         = [string]$cfg.exeName
$FromVersion     = [string]$cfg.fromVersion
$TargetVersion   = [string]$cfg.targetVersion
$TargetTag       = [string]$cfg.targetTag
$TargetPID       = [int]$cfg.targetPid
$SkipRelaunch    = [bool]$cfg.skipRelaunch
$ConfirmWaitSec  = [int]$cfg.confirmWaitSec

function Write-UpdateLog {
    param([string]$Message)
    $ts = Get-Date -Format "yyyy-MM-dd HH:mm:ss"
    $line = "[$ts] $Message" + [Environment]::NewLine
    try {
        [System.IO.File]::AppendAllText($LogPath, $line, [System.Text.UTF8Encoding]::new($false))
    } catch {}
}

function Save-UpdateState {
    param(
        [string]$Phase,
        [string]$LastError = ""
    )
    if ([string]::IsNullOrWhiteSpace($StatePath)) { return }
    try {
        $obj = [ordered]@{
            phase           = $Phase
            fromVersion     = $FromVersion
            targetVersion   = $TargetVersion
            targetTag       = $TargetTag
            installDir      = $InstallDir
            dataRoot        = $DataRoot
            stagingDir      = $StagingDir
            backupDir       = $BackupDir
            configBackupDir = $ConfigBackupDir
            updatedAt       = (Get-Date -Format "yyyy-MM-dd HH:mm:ss")
            lastError       = $LastError
        }
        $json = $obj | ConvertTo-Json -Depth 4
        $tmp = "$StatePath.tmp"
        [System.IO.File]::WriteAllText($tmp, $json, [System.Text.UTF8Encoding]::new($false))
        Move-Item -LiteralPath $tmp -Destination $StatePath -Force
    } catch {
        Write-UpdateLog "WARN: failed saving state phase=$Phase : $($_.Exception.Message)"
    }
}

function Invoke-FiniteRetry {
    param(
        [scriptblock]$Action,
        [string]$Label,
        [int]$MaxAttempts = 6,
        [int]$DelayMs = 500
    )
    for ($attempt = 1; $attempt -le $MaxAttempts; $attempt++) {
        try {
            & $Action
            return
        } catch {
            if ($attempt -ge $MaxAttempts) {
                throw ("$Label 失败（已重试 $MaxAttempts 次）：文件被占用或可能被杀毒软件拦截/隔离，请检查杀软隔离区后重试，或退出程序后手动覆盖更新。详情: " + $_.Exception.Message)
            }
            Write-UpdateLog "Retry $attempt/$MaxAttempts for $Label : $($_.Exception.Message)"
            Start-Sleep -Milliseconds $DelayMs
        }
    }
}

$TargetExe      = Join-Path $InstallDir $ExeName
$TargetExeOld   = Join-Path $InstallDir "$ExeName.old"
$StagedExe      = Join-Path $ExtractDir $ExeName
$TargetPlugins  = Join-Path $InstallDir "plugins"
$TargetPlgOld   = Join-Path $InstallDir "plugins.old"
$StagedPlugins  = Join-Path $ExtractDir "plugins"
$BackupExe      = Join-Path $BackupDir $ExeName
$BackupPlugins  = Join-Path $BackupDir "plugins"

function Invoke-FullRollback {
    param([string]$Reason)
    Write-UpdateLog "Rolling back to old version. Reason: $Reason"
    try {
        if (Test-Path -LiteralPath $TargetExeOld) {
            if (Test-Path -LiteralPath $TargetExe) {
                Remove-Item -LiteralPath $TargetExe -Force -ErrorAction SilentlyContinue
            }
            Move-Item -LiteralPath $TargetExeOld -Destination $TargetExe -Force
        } elseif (Test-Path -LiteralPath $BackupExe) {
            Copy-Item -LiteralPath $BackupExe -Destination $TargetExe -Force
        }

        if (Test-Path -LiteralPath $TargetPlgOld) {
            if (Test-Path -LiteralPath $TargetPlugins) {
                Remove-Item -LiteralPath $TargetPlugins -Recurse -Force -ErrorAction SilentlyContinue
            }
            Move-Item -LiteralPath $TargetPlgOld -Destination $TargetPlugins -Force
        } elseif (Test-Path -LiteralPath $BackupPlugins) {
            if (Test-Path -LiteralPath $TargetPlugins) {
                Remove-Item -LiteralPath $TargetPlugins -Recurse -Force -ErrorAction SilentlyContinue
            }
            Copy-Item -LiteralPath $BackupPlugins -Destination $TargetPlugins -Recurse -Force
        }

        # Restore settings.yaml and schemes/ backup for rollback compatibility
        if (-not [string]::IsNullOrWhiteSpace($ConfigBackupDir) -and (Test-Path -LiteralPath $ConfigBackupDir) -and -not [string]::IsNullOrWhiteSpace($DataRoot)) {
            $cfgBak = Join-Path $ConfigBackupDir "config\settings.yaml"
            if (Test-Path -LiteralPath $cfgBak) {
                $cfgDst = Join-Path $DataRoot "config\settings.yaml"
                $null = New-Item -ItemType Directory -Path (Split-Path -Parent $cfgDst) -Force
                Copy-Item -LiteralPath $cfgBak -Destination $cfgDst -Force
            }
            $schBak = Join-Path $ConfigBackupDir "schemes"
            if (Test-Path -LiteralPath $schBak) {
                $schDst = Join-Path $DataRoot "schemes"
                if (Test-Path -LiteralPath $schDst) {
                    Remove-Item -LiteralPath $schDst -Recurse -Force -ErrorAction SilentlyContinue
                }
                Copy-Item -LiteralPath $schBak -Destination $schDst -Recurse -Force
            }
            Write-UpdateLog "Restored settings.yaml and schemes/ from $ConfigBackupDir"
        }
        Write-UpdateLog "Rollback completed cleanly."
    } catch {
        Write-UpdateLog "ERROR during rollback: $($_.Exception.Message)"
    }
    Save-UpdateState -Phase "rolled_back" -LastError $Reason
}

Write-UpdateLog "Starting OmniForge in-place update (pid=$TargetPID, from=$FromVersion, to=$TargetTag, installDir=$InstallDir)"

# 1. Wait for current OmniForge process to exit cleanly (up to 30 seconds)
if ($TargetPID -gt 0) {
    $deadline = (Get-Date).AddSeconds(30)
    while ((Get-Date) -lt $deadline) {
        $proc = Get-Process -Id $TargetPID -ErrorAction SilentlyContinue
        if ($null -eq $proc) { break }
        Start-Sleep -Milliseconds 250
    }
    Start-Sleep -Milliseconds 400
}

if (-not (Test-Path -LiteralPath $StagedExe)) {
    $msg = "暂存的更新主程序不存在: $StagedExe"
    Write-UpdateLog "ERROR: $msg"
    Save-UpdateState -Phase "rolled_back" -LastError $msg
    exit 1
}

# 2. Backup existing executable and bundled plugins ONLY (never touch OmniForge_Data)
if (Test-Path -LiteralPath $BackupDir) {
    Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue
}
$null = New-Item -ItemType Directory -Path $BackupDir -Force

if (Test-Path -LiteralPath $TargetExe) {
    Copy-Item -LiteralPath $TargetExe -Destination $BackupExe -Force
}
if (Test-Path -LiteralPath $TargetPlugins) {
    Copy-Item -LiteralPath $TargetPlugins -Destination $BackupPlugins -Recurse -Force
}
Save-UpdateState -Phase "backed_up"
Write-UpdateLog "Backed up existing $ExeName and plugins/"

try {
    # 3. Replace OmniForge.exe via .old rename with finite retry (detects AV / file lock)
    if (Test-Path -LiteralPath $TargetExeOld) {
        Remove-Item -LiteralPath $TargetExeOld -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $TargetExe) {
        Invoke-FiniteRetry -Label "重命名旧版 $ExeName" -Action {
            Move-Item -LiteralPath $TargetExe -Destination $TargetExeOld -Force
        }
    }
    Invoke-FiniteRetry -Label "写入新版 $ExeName" -Action {
        Copy-Item -LiteralPath $StagedExe -Destination $TargetExe -Force
    }
    Write-UpdateLog "Replaced $ExeName via .old swap"

    # 4. Replace bundled plugins/ via .old rename with finite retry
    if (Test-Path -LiteralPath $StagedPlugins) {
        $TempPluginsNew = Join-Path $InstallDir "plugins.updating"
        if (Test-Path -LiteralPath $TempPluginsNew) {
            Remove-Item -LiteralPath $TempPluginsNew -Recurse -Force
        }
        if (Test-Path -LiteralPath $TargetPlgOld) {
            Remove-Item -LiteralPath $TargetPlgOld -Recurse -Force -ErrorAction SilentlyContinue
        }
        Copy-Item -LiteralPath $StagedPlugins -Destination $TempPluginsNew -Recurse -Force
        if (Test-Path -LiteralPath $TargetPlugins) {
            Invoke-FiniteRetry -Label "重命名旧版 plugins 目录" -Action {
                Move-Item -LiteralPath $TargetPlugins -Destination $TargetPlgOld -Force
            }
        }
        Invoke-FiniteRetry -Label "切换新版 plugins 目录" -Action {
            Move-Item -LiteralPath $TempPluginsNew -Destination $TargetPlugins -Force
        }
        Write-UpdateLog "Replaced plugins/ via .old swap"
    }

    Save-UpdateState -Phase "replaced"
    Save-UpdateState -Phase "pending_confirm"
    Write-UpdateLog "Replacement complete; backups & .old retained until new version confirms startup."
} catch {
    $errMsg = $_.Exception.Message
    Write-UpdateLog "ERROR during replacement: $errMsg"
    Invoke-FullRollback -Reason $errMsg
    if (-not $SkipRelaunch -and (Test-Path -LiteralPath $TargetExe)) {
        Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir | Out-Null
    }
    exit 1
}

# 5. Relaunch updated OmniForge.exe and watch briefly for immediate startup crash
if (-not $SkipRelaunch -and (Test-Path -LiteralPath $TargetExe)) {
    Write-UpdateLog "Relaunching updated $TargetExe (watch=${ConfirmWaitSec}s)"
    $newProc = Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir -PassThru
    if ($ConfirmWaitSec -gt 0 -and $null -ne $newProc) {
        # Cache Process.Handle on PowerShell 5.1 so ExitCode is populated reliably after process exit.
        try { $null = $newProc.Handle } catch {}
        $watchDeadline = (Get-Date).AddSeconds($ConfirmWaitSec)
        while ((Get-Date) -lt $watchDeadline) {
            Start-Sleep -Milliseconds 300
            if (Test-Path -LiteralPath $StatePath) {
                try {
                    $curState = ([System.IO.File]::ReadAllText($StatePath, [System.Text.Encoding]::UTF8) | ConvertFrom-Json)
                    if ($curState.phase -eq "confirmed") {
                        Write-UpdateLog "New version confirmed startup successfully."
                        exit 0
                    }
                } catch {}
            }
            $newProc.Refresh()
            if ($newProc.HasExited) {
                try { $newProc.WaitForExit(100) | Out-Null } catch {}
                $code = $newProc.ExitCode
                $confirmedNow = $false
                if (Test-Path -LiteralPath $StatePath) {
                    try {
                        $curState = ([System.IO.File]::ReadAllText($StatePath, [System.Text.Encoding]::UTF8) | ConvertFrom-Json)
                        if ($curState.phase -eq "confirmed") { $confirmedNow = $true }
                    } catch {}
                }
                if ($confirmedNow) {
                    Write-UpdateLog "New version confirmed startup before exiting (exitCode=$code)."
                    exit 0
                }
                Write-UpdateLog "ERROR: New version exited immediately before confirming startup (exitCode=$code)"
                Invoke-FullRollback -Reason "新版程序启动后异常退出（退出码 $code），已自动回滚旧版本与旧配置。"
                if (Test-Path -LiteralPath $TargetExe) {
                    Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir | Out-Null
                }
                exit 1
            }
        }
    }
}
exit 0
`

// FormatShortSHA returns a concise 16-char preview of a SHA-256 hex digest for UI display.
func FormatShortSHA(hexDigest string) string {
	h := strings.TrimSpace(hexDigest)
	if len(h) <= 16 {
		return h
	}
	return fmt.Sprintf("%s…%s", h[:12], h[len(h)-8:])
}
