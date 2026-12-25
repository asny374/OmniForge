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
// OmniForge.exe and bundled plugins/ in InstallDir while leaving OmniForge_Data
// and all user project folders completely untouched.
type ApplyPlan struct {
	InstallDir   string
	DataRoot     string
	StagingDir   string
	ExtractDir   string
	BackupDir    string
	ScriptPath   string
	ManifestPath string
	LogPath      string
	ExeName      string
	TargetPID    int
	SkipRelaunch bool // For automated tests
}

type applyManifest struct {
	InstallDir   string `json:"installDir"`
	ExtractDir   string `json:"extractDir"`
	BackupDir    string `json:"backupDir"`
	StagingDir   string `json:"stagingDir"`
	LogPath      string `json:"logPath"`
	ExeName      string `json:"exeName"`
	TargetPID    int    `json:"targetPid"`
	SkipRelaunch bool   `json:"skipRelaunch"`
}

// PrepareApplyPlan validates paths/writability and writes the UTF-8 manifest and UTF-8-BOM PowerShell helper script.
func PrepareApplyPlan(installDir, dataRoot string, staged *StagedUpdate, targetPID int, skipRelaunch bool) (ApplyPlan, error) {
	if staged == nil {
		return ApplyPlan{}, apperr.New(apperr.CodeContextMissing, "尚未下载并校验更新包，请先点击下载更新。", "staged is nil")
	}
	inst := sysinfo.ExpandLongPath(strings.TrimSpace(installDir))
	if inst == "" {
		return ApplyPlan{}, apperr.New(apperr.CodeInvalidPath, "无法确定当前程序安装目录。", "empty installDir")
	}
	extractDir := sysinfo.ExpandLongPath(strings.TrimSpace(staged.ExtractDir))
	stagingDir := sysinfo.ExpandLongPath(strings.TrimSpace(staged.StagingDir))
	exeName := "OmniForge.exe"

	stagedExe := filepath.Join(extractDir, exeName)
	stInfo, err := os.Stat(stagedExe)
	if err != nil || stInfo.IsDir() || stInfo.Size() == 0 {
		return ApplyPlan{}, apperr.New(apperr.CodeFileNotFound, "暂存更新包已失效或缺少 OmniForge.exe，请重新下载更新。", stagedExe)
	}
	// Extra defense-in-depth: ensure extractDir never contains OmniForge_Data
	if _, err := os.Stat(filepath.Join(extractDir, "OmniForge_Data")); err == nil {
		return ApplyPlan{}, apperr.New(apperr.CodeBlocked, "检测到更新包异常包含 OmniForge_Data，为保护用户数据已中止更新。", extractDir)
	}

	// Verify installDir is writable before quitting the app
	if err := probeWritableDir(inst); err != nil {
		return ApplyPlan{}, apperr.Wrap(
			apperr.CodeBlocked,
			"当前程序目录无写入权限（例如位于受保护的系统目录），请以管理员权限运行或手动下载替换。",
			inst,
			err,
		)
	}

	backupDir := filepath.Join(stagingDir, "backup")
	logPath := filepath.Join(stagingDir, "apply.log")
	manifestPath := filepath.Join(stagingDir, "apply_manifest.json")
	scriptPath := filepath.Join(stagingDir, "apply_update.ps1")

	manifest := applyManifest{
		InstallDir:   inst,
		ExtractDir:   extractDir,
		BackupDir:    backupDir,
		StagingDir:   stagingDir,
		LogPath:      logPath,
		ExeName:      exeName,
		TargetPID:    targetPID,
		SkipRelaunch: skipRelaunch,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化更新清单失败。", manifestPath, err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入更新清单失败。", manifestPath, err)
	}

	// Write PowerShell script with UTF-8 BOM so Windows PowerShell 5.1 always decodes UTF-8 properly.
	bom := []byte{0xEF, 0xBB, 0xBF}
	scriptContent := append(bom, []byte(inPlaceApplyPowerShellScript)...)
	if err := os.WriteFile(scriptPath, scriptContent, 0o644); err != nil {
		return ApplyPlan{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入更新辅助脚本失败。", scriptPath, err)
	}

	return ApplyPlan{
		InstallDir:   inst,
		DataRoot:     sysinfo.ExpandLongPath(strings.TrimSpace(dataRoot)),
		StagingDir:   stagingDir,
		ExtractDir:   extractDir,
		BackupDir:    backupDir,
		ScriptPath:   scriptPath,
		ManifestPath: manifestPath,
		LogPath:      logPath,
		ExeName:      exeName,
		TargetPID:    targetPID,
		SkipRelaunch: skipRelaunch,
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

// inPlaceApplyPowerShellScript replaces ONLY OmniForge.exe and bundled plugins/ in InstallDir.
// It NEVER modifies OmniForge_Data or any other user folders. On failure it rolls back from BackupDir.
const inPlaceApplyPowerShellScript = `param(
    [Parameter(Mandatory = $true)]
    [string]$ManifestPath
)

$ErrorActionPreference = "Stop"

$rawJson = [System.IO.File]::ReadAllText($ManifestPath, [System.Text.Encoding]::UTF8)
$cfg = $rawJson | ConvertFrom-Json

$InstallDir   = [string]$cfg.installDir
$ExtractDir   = [string]$cfg.extractDir
$BackupDir    = [string]$cfg.backupDir
$StagingDir   = [string]$cfg.stagingDir
$LogPath      = [string]$cfg.logPath
$ExeName      = [string]$cfg.exeName
$TargetPID    = [int]$cfg.targetPid
$SkipRelaunch = [bool]$cfg.skipRelaunch

function Write-UpdateLog {
    param([string]$Message)
    $ts = Get-Date -Format "yyyy-MM-dd HH:mm:ss"
    $line = "[$ts] $Message" + [Environment]::NewLine
    try {
        [System.IO.File]::AppendAllText($LogPath, $line, [System.Text.UTF8Encoding]::new($false))
    } catch {
        # Best effort logging
    }
}

Write-UpdateLog "Starting OmniForge in-place update (pid=$TargetPID, installDir=$InstallDir)"

# 1. Wait for current OmniForge process to exit cleanly (up to 30 seconds)
if ($TargetPID -gt 0) {
    $deadline = (Get-Date).AddSeconds(30)
    while ((Get-Date) -lt $deadline) {
        $proc = Get-Process -Id $TargetPID -ErrorAction SilentlyContinue
        if ($null -eq $proc) {
            break
        }
        Start-Sleep -Milliseconds 250
    }
    Start-Sleep -Milliseconds 400
}

$TargetExe      = Join-Path $InstallDir $ExeName
$StagedExe      = Join-Path $ExtractDir $ExeName
$TargetPlugins  = Join-Path $InstallDir "plugins"
$StagedPlugins  = Join-Path $ExtractDir "plugins"
$BackupExe      = Join-Path $BackupDir $ExeName
$BackupPlugins  = Join-Path $BackupDir "plugins"

if (-not (Test-Path -LiteralPath $StagedExe)) {
    Write-UpdateLog "ERROR: Staged executable missing: $StagedExe"
    exit 1
}

if (Test-Path -LiteralPath $BackupDir) {
    Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue
}
$null = New-Item -ItemType Directory -Path $BackupDir -Force

# 2. Backup existing executable and bundled plugins ONLY (never touch OmniForge_Data)
if (Test-Path -LiteralPath $TargetExe) {
    Copy-Item -LiteralPath $TargetExe -Destination $BackupExe -Force
    Write-UpdateLog "Backed up existing $ExeName"
}
if (Test-Path -LiteralPath $TargetPlugins) {
    Copy-Item -LiteralPath $TargetPlugins -Destination $BackupPlugins -Recurse -Force
    Write-UpdateLog "Backed up existing plugins/"
}

try {
    # 3. Replace OmniForge.exe with retry (in case Windows Defender / OS briefly holds lock)
    $replacedExe = $false
    for ($i = 0; $i -lt 15; $i++) {
        try {
            Copy-Item -LiteralPath $StagedExe -Destination $TargetExe -Force
            $replacedExe = $true
            break
        } catch {
            if ($i -eq 14) { throw }
            Start-Sleep -Milliseconds 300
        }
    }
    if (-not $replacedExe) {
        throw "Failed to replace $TargetExe"
    }
    Write-UpdateLog "Replaced $ExeName successfully"

    # 4. Replace bundled plugins/ directory if present in update package
    if (Test-Path -LiteralPath $StagedPlugins) {
        $TempPluginsNew = Join-Path $InstallDir "plugins.updating"
        $TempPluginsOld = Join-Path $InstallDir "plugins.previous"
        if (Test-Path -LiteralPath $TempPluginsNew) {
            Remove-Item -LiteralPath $TempPluginsNew -Recurse -Force
        }
        if (Test-Path -LiteralPath $TempPluginsOld) {
            Remove-Item -LiteralPath $TempPluginsOld -Recurse -Force
        }
        Copy-Item -LiteralPath $StagedPlugins -Destination $TempPluginsNew -Recurse -Force
        if (Test-Path -LiteralPath $TargetPlugins) {
            Move-Item -LiteralPath $TargetPlugins -Destination $TempPluginsOld -Force
        }
        Move-Item -LiteralPath $TempPluginsNew -Destination $TargetPlugins -Force
        if (Test-Path -LiteralPath $TempPluginsOld) {
            Remove-Item -LiteralPath $TempPluginsOld -Recurse -Force -ErrorAction SilentlyContinue
        }
        Write-UpdateLog "Replaced plugins/ successfully"
    }

    Write-UpdateLog "Update applied successfully. OmniForge_Data and user projects were untouched."
} catch {
    $errMsg = $_.Exception.Message
    Write-UpdateLog "ERROR during apply: $errMsg — attempting rollback"
    try {
        if (Test-Path -LiteralPath $BackupExe) {
            Copy-Item -LiteralPath $BackupExe -Destination $TargetExe -Force
        }
        if (Test-Path -LiteralPath $BackupPlugins) {
            if (Test-Path -LiteralPath $TargetPlugins) {
                Remove-Item -LiteralPath $TargetPlugins -Recurse -Force -ErrorAction SilentlyContinue
            }
            Copy-Item -LiteralPath $BackupPlugins -Destination $TargetPlugins -Recurse -Force
        }
        Write-UpdateLog "Rollback succeeded."
    } catch {
        Write-UpdateLog "ERROR during rollback: $($_.Exception.Message)"
    }
    if (-not $SkipRelaunch -and (Test-Path -LiteralPath $TargetExe)) {
        Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir | Out-Null
    }
    exit 1
}

# 5. Cleanup staging artifacts (keep apply.log for auditability)
try {
    $zipPath = Join-Path $StagingDir "package.zip"
    if (Test-Path -LiteralPath $zipPath) { Remove-Item -LiteralPath $zipPath -Force -ErrorAction SilentlyContinue }
    if (Test-Path -LiteralPath $ExtractDir) { Remove-Item -LiteralPath $ExtractDir -Recurse -Force -ErrorAction SilentlyContinue }
    if (Test-Path -LiteralPath $BackupDir) { Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue }
} catch {
    # Ignore non-fatal cleanup errors
}

# 6. Relaunch updated OmniForge.exe
if (-not $SkipRelaunch -and (Test-Path -LiteralPath $TargetExe)) {
    Write-UpdateLog "Relaunching $TargetExe"
    Start-Process -FilePath $TargetExe -WorkingDirectory $InstallDir | Out-Null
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
