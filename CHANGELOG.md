# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.4.2] - 2026-12-25

### Added
- Fresh-clone dependency bootstrap script (`scripts/deps.ps1`) that automatically downloads modules, creates `vendor/`, and applies `patches/*.patch`.
- GitHub Actions CI workflow (`.github/workflows/build.yml`) with `go vet` / `govulncheck`, Dependabot configuration, and tag-triggered release workflow (`.github/workflows/release.yml`) with `SHA256SUMS.txt` generation.
- Unified application version injection via `scripts/build.ps1 -Version` (`-ldflags -X`), plus embedded Windows application icon and version metadata (`build/windows/icon.ico`).
- Diagnostic bundle sensitive-data redaction with export preview confirmation dialog and `SECURITY.md`.
- Go parser fuzz test targets (sparse, super, AVB, boot, sdat, payload) and frontend test/typecheck/Prettier format-check scripts.
- Project documentation: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `THIRD_PARTY_NOTICES.md`, and issue templates.

### Changed
- Rewrote `README.md` with quick-start instructions, feature list, capability boundaries, and version injection usage.
- Auto-filled default `fs_config` and SELinux labels when repacking ext4 / EROFS worktrees with missing metadata.
- Updated `go.mod` toolchain to `go1.27.5`.

### Removed
- 移除 P1–P8 预检系统、兼容表与截图占位。

### Fixed
- Normalized Windows 8.3 short paths (`RUNNER~1`) via `GetLongPathName` to avoid path comparison and deduplication mismatches.
- Passed `TMPDIR` to Cygwin `mkfs.erofs.exe --tar=f` so `diskbuf` initialization works when `/tmp` does not exist.
- Fixed cross-platform path parsing in `rommeta`, added Windows build tag to Windows-only `sysinfo` tests, and set Prettier `endOfLine: "auto"` for Windows CI checkouts.

## [1.4.1] - 2026-12-25

### Added
- Initial public release of OmniForge for Windows 11 x64 (`OmniForge.exe` with bundled `samsung-odin.exe`, `huawei-updateapp.exe`, and `oppo-ofp.exe` plugins).
- Firmware unpack, inspect, edit, preflight (P1–P8), AVB offline re-signing, and repack workflows for Xiaomi fastboot packages, `payload.bin`, `super`, `boot` / `vendor_boot`, `ext4`, `EROFS`, and read-only `F2FS` inspection/extraction.
