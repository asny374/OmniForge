# Ensures vendor/ exists and every patches/*.patch is applied to it.
#
# vendor/ is not committed. On a fresh clone this downloads the Go modules,
# vendors them, then applies the local dependency patches, so the result
# matches the maintainer's build. On a tree that already has vendor/ it only
# verifies the patches and applies any that are missing.
#
# Requires git (used as the patch tool; works in a plain folder too).
# Falls back to the default Git for Windows install location when git is
# not on PATH (e.g. a terminal opened before Git was installed).

function Invoke-GitApply {
    # Runs `git apply` and returns its exit code without letting stderr
    # abort the caller. Windows PowerShell 5.1 turns redirected native
    # stderr into a terminating NativeCommandError when
    # $ErrorActionPreference is "Stop", which would kill the
    # already-applied check below before it can inspect the exit code.
    param(
        [Parameter(Mandatory = $true)][string]$GitExe,
        [Parameter(Mandatory = $true)][string[]]$Arguments,
        [switch]$Quiet
    )
    $previous = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        if ($Quiet) {
            & $GitExe @Arguments 2>$null | Out-Null
        } else {
            & $GitExe @Arguments
        }
        return $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }
}

function Initialize-OmniForgeDeps {
    param([Parameter(Mandatory = $true)][string]$RepoRoot)

    $gitCmd = Get-Command git -ErrorAction SilentlyContinue
    if ($gitCmd) {
        $gitExe = $gitCmd.Source
    } elseif (Test-Path "$env:ProgramFiles\Git\cmd\git.exe") {
        $gitExe = "$env:ProgramFiles\Git\cmd\git.exe"
    } else {
        throw "git not found. Install Git for Windows (https://git-scm.com/) and retry."
    }

    Push-Location $RepoRoot
    try {
        if (-not (Test-Path "vendor\modules.txt")) {
            Write-Host "[deps] vendor/ not found, downloading Go modules..."
            & go mod download
            if ($LASTEXITCODE -ne 0) { throw "go mod download failed with exit code $LASTEXITCODE" }
            & go mod vendor
            if ($LASTEXITCODE -ne 0) { throw "go mod vendor failed with exit code $LASTEXITCODE" }
        }

        $patches = Get-ChildItem -Path "patches" -Filter "*.patch" -ErrorAction SilentlyContinue |
            Sort-Object Name
        foreach ($patch in $patches) {
            $check = Invoke-GitApply -GitExe $gitExe -Quiet -Arguments @(
                "apply", "--check", "--ignore-whitespace", $patch.FullName)
            if ($check -eq 0) {
                Write-Host "[deps] applying $($patch.Name)"
                $applied = Invoke-GitApply -GitExe $gitExe -Arguments @(
                    "apply", "--ignore-whitespace", $patch.FullName)
                if ($applied -ne 0) { throw "Failed to apply patch $($patch.Name)" }
            } else {
                # Not applicable: accept only if it is already applied.
                $reverse = Invoke-GitApply -GitExe $gitExe -Quiet -Arguments @(
                    "apply", "--reverse", "--check", "--ignore-whitespace", $patch.FullName)
                if ($reverse -ne 0) {
                    throw "Patch $($patch.Name) neither applies nor is already applied. Delete vendor/ and retry."
                }
            }
        }
    } finally {
        Pop-Location
    }
}
