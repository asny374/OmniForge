# OmniForge Reproducible Single-Command Build Script (Spec Section 0 & Section 12)
# Builds frontend MD3 assets and compiles static pure-Go (CGO_ENABLED=0) Windows 11 desktop binary.
# On a fresh clone it first downloads Go modules, vendors them and applies patches/*.patch
# (see scripts/deps.ps1), so no pre-existing vendor/ or .toolchain/ is required.

param([string]$OutputDirectory)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
. (Join-Path $RepoRoot "scripts\env.ps1")
. (Join-Path $RepoRoot "scripts\deps.ps1")
Initialize-OmniForgeDeps -RepoRoot $RepoRoot

Write-Host "[1/3] Building MD3 frontend assets (TypeScript strict check + Vite bundle)..."
Set-Location (Join-Path $RepoRoot "frontend")
if (-not (Test-Path -LiteralPath "node_modules\.bin\vite.cmd")) {
    & npm.cmd ci
    if ($LASTEXITCODE -ne 0) { throw "Installing locked frontend dependencies failed." }
}
& npm.cmd run build
if ($LASTEXITCODE -ne 0) {
    throw "Frontend build failed with exit code $LASTEXITCODE"
}

Write-Host "[2/3] Building OmniForge.exe static desktop binary (CGO_ENABLED=0, -mod=vendor)..."
Set-Location $RepoRoot
if (-not $OutputDirectory) {
    $DesktopDir = [Environment]::GetFolderPath("Desktop")
    if (-not $DesktopDir) {
        $DesktopDir = Join-Path $env:USERPROFILE "Desktop"
    }
    $OutputDirectory = Join-Path $DesktopDir "OmniForge-Program"
}
$null = New-Item -ItemType Directory -Path $OutputDirectory -Force
$OutExe = Join-Path $OutputDirectory "OmniForge.exe"
& go build -mod=vendor -tags "desktop,production" -ldflags "-s -w -H windowsgui" -o $OutExe .
if ($LASTEXITCODE -ne 0) {
    throw "Go build failed with exit code $LASTEXITCODE"
}

Write-Host "[3/3] Building bundled Spec Section 8 JSON Lines plugins into plugins/..."
$PluginsOutDir = Join-Path $OutputDirectory "plugins"
$null = New-Item -ItemType Directory -Path $PluginsOutDir -Force
$SamsungPluginExe = Join-Path $PluginsOutDir "samsung-odin.exe"
& go build -mod=vendor -ldflags "-s -w" -o $SamsungPluginExe ./cmd/plugins/samsung-odin
if ($LASTEXITCODE -ne 0) {
    throw "Building samsung-odin plugin failed with exit code $LASTEXITCODE"
}
$HuaweiPluginExe = Join-Path $PluginsOutDir "huawei-updateapp.exe"
& go build -mod=vendor -ldflags "-s -w" -o $HuaweiPluginExe ./cmd/plugins/huawei-updateapp
if ($LASTEXITCODE -ne 0) {
    throw "Building huawei-updateapp plugin failed with exit code $LASTEXITCODE"
}
$OppoPluginExe = Join-Path $PluginsOutDir "oppo-ofp.exe"
& go build -mod=vendor -ldflags "-s -w" -o $OppoPluginExe ./cmd/plugins/oppo-ofp
if ($LASTEXITCODE -ne 0) {
    throw "Building oppo-ofp plugin failed with exit code $LASTEXITCODE"
}

$Info = Get-Item $OutExe
$PlgInfo = Get-Item $SamsungPluginExe
$HwInfo = Get-Item $HuaweiPluginExe
$OppoInfo = Get-Item $OppoPluginExe
Write-Host ("Build succeeded: {0} ({1:N2} MiB) + plugins [samsung-odin.exe {2:N2} MiB, huawei-updateapp.exe {3:N2} MiB, oppo-ofp.exe {4:N2} MiB]" -f $Info.FullName, ($Info.Length / 1MB), ($PlgInfo.Length / 1MB), ($HwInfo.Length / 1MB), ($OppoInfo.Length / 1MB))
