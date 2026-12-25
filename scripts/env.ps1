# OmniForge reproducible build environment bootstrap.
# Automatically prefers workspace-local portable toolchains in .toolchain/ if present,
# without mutating system-wide environment variables or registry entries.

$RepoRoot = Split-Path -Parent $PSScriptRoot
$ToolchainRoot = Join-Path $RepoRoot ".toolchain"

$PortableGoBin = Join-Path $ToolchainRoot "go\bin"
$PortableGoPathBin = Join-Path $ToolchainRoot "gopath\bin"
$PortableNodeDir = Join-Path $ToolchainRoot "node"
$PortableGitCmd = Join-Path $ToolchainRoot "mingit\cmd"

$ExtraPaths = @()
if (Test-Path $PortableGoBin) {
    $env:GOROOT = Join-Path $ToolchainRoot "go"
    $ExtraPaths += $PortableGoBin
}
if (Test-Path (Join-Path $ToolchainRoot "gopath")) {
    $env:GOPATH = Join-Path $ToolchainRoot "gopath"
    $ExtraPaths += $PortableGoPathBin
}
if (Test-Path (Join-Path $ToolchainRoot "go-cache")) {
    $env:GOCACHE = Join-Path $ToolchainRoot "go-cache"
}
if (Test-Path $PortableNodeDir) {
    $ExtraPaths += $PortableNodeDir
}
if (Test-Path (Join-Path $ToolchainRoot "npm-cache")) {
    $env:npm_config_cache = Join-Path $ToolchainRoot "npm-cache"
}
if (Test-Path $PortableGitCmd) {
    $ExtraPaths += $PortableGitCmd
}

if ($ExtraPaths.Count -gt 0) {
    $env:PATH = ($ExtraPaths -join ";") + ";" + $env:PATH
}

# Spec Section 0: Pure Go build, CGO disabled
$env:CGO_ENABLED = "0"
if (Test-Path $PortableGoBin) {
    # Portable toolchain is pinned; do not download another one.
    $env:GOTOOLCHAIN = "local"
} elseif (-not $env:GOTOOLCHAIN) {
    # System Go: allow downloading the toolchain version named in go.mod,
    # so a fresh clone builds even with an older Go installed.
    $env:GOTOOLCHAIN = "auto"
}
