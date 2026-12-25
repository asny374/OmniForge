# OmniForge Reproducible Single-Command Build Script (Spec Section 0 & Section 12)
# Builds frontend MD3 assets and compiles static pure-Go (CGO_ENABLED=0) Windows 11 desktop binary.
# On a fresh clone it first downloads Go modules, vendors them and applies patches/*.patch
# (see scripts/deps.ps1), so no pre-existing vendor/ or .toolchain/ is required.

param(
    [string]$OutputDirectory,
    [string]$Version
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
. (Join-Path $RepoRoot "scripts\env.ps1")
. (Join-Path $RepoRoot "scripts\deps.ps1")
Initialize-OmniForgeDeps -RepoRoot $RepoRoot

function Invoke-GitCapture {
    param(
        [Parameter(Mandatory = $true)][string]$GitExe,
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )
    $previous = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $output = & $GitExe @Arguments 2>$null
        return [PSCustomObject]@{
            ExitCode = $LASTEXITCODE
            Lines    = @($output)
        }
    } finally {
        $ErrorActionPreference = $previous
    }
}

function Resolve-OmniForgeVersion {
    param(
        [Parameter(Mandatory = $true)][string]$RepoRoot,
        [string]$RequestedVersion
    )
    $semverPattern = '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$'
    $raw = if ($null -ne $RequestedVersion) { $RequestedVersion.Trim() } else { "" }

    if ($raw -ne "") {
        $normalized = $raw -replace '^[vV]', ''
        if ($normalized -notmatch $semverPattern) {
            throw "Invalid -Version '$RequestedVersion'. Expected semver such as 1.4.2, v1.4.2, or 0.0.0-dev+abc1234."
        }
        return $normalized
    }

    $gitCmd = Get-Command git -ErrorAction SilentlyContinue
    $gitExe = $null
    if ($gitCmd) {
        $gitExe = $gitCmd.Source
    } elseif (Test-Path "$env:ProgramFiles\Git\cmd\git.exe") {
        $gitExe = "$env:ProgramFiles\Git\cmd\git.exe"
    }

    if ($gitExe) {
        $tagRes = Invoke-GitCapture -GitExe $gitExe -Arguments @("-C", $RepoRoot, "tag", "--points-at", "HEAD")
        if ($tagRes.ExitCode -eq 0) {
            foreach ($line in $tagRes.Lines) {
                $candidate = ("$line").Trim() -replace '^[vV]', ''
                if ($candidate -match $semverPattern) {
                    return $candidate
                }
            }
        }

        $shaRes = Invoke-GitCapture -GitExe $gitExe -Arguments @("-C", $RepoRoot, "rev-parse", "--short", "HEAD")
        if ($shaRes.ExitCode -eq 0 -and $shaRes.Lines.Count -gt 0) {
            $shortSha = ("$($shaRes.Lines[0])").Trim()
            if ($shortSha -match '^[0-9A-Za-z]+$') {
                $devVer = "0.0.0-dev+$shortSha"
                if ($devVer -match $semverPattern) {
                    return $devVer
                }
            }
        }
    }

    return "0.0.0-dev"
}

$BuildVersion = Resolve-OmniForgeVersion -RepoRoot $RepoRoot -RequestedVersion $Version
Write-Host "[version] OmniForge AppVersion=$BuildVersion"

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

Write-Host "[2/3] Building OmniForge.exe v$BuildVersion static desktop binary (CGO_ENABLED=0, -mod=vendor)..."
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
$IconPath = Join-Path $RepoRoot "build\windows\icon.ico"
$WinResScript = Join-Path $RepoRoot "scripts\gen_winres.go"
$SysoPath = Join-Path $RepoRoot "rsrc_windows_amd64.syso"
if (-not (Test-Path -LiteralPath $IconPath)) {
    throw "Application icon not found at $IconPath"
}
& go run -mod=vendor $WinResScript -ico $IconPath -version $BuildVersion -product "OmniForge" -description "Android firmware unpack, edit, preflight and repack workbench" -out $SysoPath
if ($LASTEXITCODE -ne 0) {
    throw "Generating Windows resource file failed with exit code $LASTEXITCODE"
}
try {
    $LdFlags = "-s -w -H windowsgui -X omniforge/internal/app.AppVersion=$BuildVersion"
    & go build -mod=vendor -tags "desktop,production" -ldflags $LdFlags -o $OutExe .
    if ($LASTEXITCODE -ne 0) {
        throw "Go build failed with exit code $LASTEXITCODE"
    }
} finally {
    if (Test-Path -LiteralPath $SysoPath) {
        Remove-Item -LiteralPath $SysoPath -Force -ErrorAction SilentlyContinue
    }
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
Write-Host ("Build succeeded (v{0}): {1} ({2:N2} MiB) + plugins [samsung-odin.exe {3:N2} MiB, huawei-updateapp.exe {4:N2} MiB, oppo-ofp.exe {5:N2} MiB]" -f $BuildVersion, $Info.FullName, ($Info.Length / 1MB), ($PlgInfo.Length / 1MB), ($HwInfo.Length / 1MB), ($OppoInfo.Length / 1MB))
