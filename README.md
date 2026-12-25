# OmniForge

Windows 11（x64）安卓固件拆解、编辑、预检、AVB 签名与打包桌面工作台（Go + Wails v2 + TypeScript）。

## 目录分离

- **源码目录**：`Desktop\OmniForge\`
- **程序产物**：`Desktop\OmniForge-Program\`（`OmniForge.exe` + `plugins\*.exe`，运行时在同级生成 `OmniForge_Data\`）

## 构建与测试

> **Windows 11 执行策略提示**：若系统默认 PowerShell 脚本执行策略为 `Restricted`（直接运行 `.ps1` 提示禁止执行脚本），可使用 `-ExecutionPolicy Bypass` 调用构建或测试脚本：
> ```powershell
> powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
> powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
> ```

```powershell
cd OmniForge
. .\scripts\env.ps1

# 测试
go vet -mod=vendor ./...
go test -mod=vendor ./...
node frontend/prop-links.test.cjs
node frontend/batch-remove.test.cjs
node frontend/frontend-fixes.test.cjs

# 构建（默认输出到 Desktop\OmniForge-Program，源码与产物完全分离）
.\scripts\build.ps1
```

## 源码结构

- `main.go` — Wails 桌面入口与全局拖拽支持
- `internal/core/` — 纯 Go 核心引擎（无 GUI 依赖）
- `internal/app/` — Wails 服务绑定与任务调度
- `cmd/plugins/` — 三星 / 华为 / OPPO 独立插件
- `frontend/` — TypeScript + Vite 前端界面
- `scripts/` — 环境、测试与构建脚本
- `vendor/` & `.toolchain/` — 离线依赖与便携构建工具链
