# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.5.0] - 2026-12-25

### Added
- 程序检查更新与原地安全更新（`internal/core/updater`、`internal/app/updater.go`、设置页「程序版本与检查更新」卡片与顶栏新版本提示）：
  - 支持启动时静默检查（可在设置中开关）及手动查询 GitHub Releases 最新版本、资产体积与更新日志。
  - 支持后台下载更新包并强制校验 `SHA256SUMS.txt`，解包白名单仅允许 `OmniForge.exe` 与内置 `plugins/`。
  - 支持一键退出并原地替换 `OmniForge.exe` 与内置 `plugins/`（失败自动回滚），完全保留 `OmniForge_Data/`（配置、工程、AVB 密钥、方案/配方、日志、用户自定义插件）与外部工程目录；同时保留前往 Release 页面与打开程序目录的手动更新入口。

### Changed
- 升级 GitHub Actions 工作流（`actions/checkout`、`setup-go`、`setup-node`、`upload-artifact` 升至 `v7`）。
- 升级 Go 依赖（`wails/v2` `v2.17.4`、`go-diskfs` `v1.9.6`、`golang.org/x/sys` `v0.51.0`），并更新 `patches/go-diskfs-v1.9.6-legacy-ext4.patch`。
- 升级前端依赖（`@material/material-color-utilities` `0.4.0`、`vite` `8.4.5`、`typescript` `5.9.3`）。
- 调整 Dependabot 为月度检查、minor/patch 分组与每生态 PR 上限，并忽略 `typescript` major 更新。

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
