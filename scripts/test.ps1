$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
. (Join-Path $RepoRoot "scripts\env.ps1")

Set-Location $RepoRoot
Write-Host "Running Go unit & integration tests (CGO_ENABLED=$env:CGO_ENABLED, -mod=vendor)..."
& go test -mod=vendor -v ./internal/...
if ($LASTEXITCODE -ne 0) {
    throw "Go tests failed with exit code $LASTEXITCODE"
}
Write-Host "All Go tests passed."
