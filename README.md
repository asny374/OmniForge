# OmniForge

Windows 11（x64）安卓固件拆解、编辑、预检、AVB 签名与打包桌面工作台（Go + Wails v2 + TypeScript）。

## 下载成品

到 [Releases](https://github.com/asny374/OmniForge/releases) 下载 `OmniForge-v*-win-x64.zip`，解压后运行 `OmniForge.exe`，`plugins` 文件夹保持与 exe 同级。运行时会在同级生成 `OmniForge_Data\`。

未做代码签名，SmartScreen 拦截时点「更多信息 → 仍要运行」。

## 功能

- 固件包拆解与打包：payload、super 动态分区、sparse、sdat、boot 镜像
- 文件系统浏览与编辑：ext4 / EROFS / F2FS
- AVB 签名与 vbmeta 处理
- 打包前预检、prop 编辑、ROM 元数据与差异对比
- 系统精简、方案与配方、设备日志分析
- 厂商插件：三星 Odin、华为 Update.app、OPPO OFP

## 从源码构建

前置：Windows 11 x64、[Go](https://go.dev/dl/)（版本见 `go.mod`，脚本允许自动下载对应 toolchain）、[Node.js LTS](https://nodejs.org/)、[Git](https://git-scm.com/)。

```powershell
git clone https://github.com/asny374/OmniForge.git
cd OmniForge
.\scripts\build.ps1
```

`build.ps1` 会自动完成：前端 `npm ci` 与构建、Go 依赖下载与 `go mod vendor`、应用 `patches\*.patch` 依赖补丁、编译主程序与三个插件。首次运行需要联网拉依赖，之后可离线构建。

默认输出到桌面 `OmniForge-Program\`（`OmniForge.exe` + `plugins\*.exe`），可用 `-OutputDirectory` 指定其他目录：

```powershell
.\scripts\build.ps1 -OutputDirectory D:\OmniForge-Program
```

> 若 PowerShell 执行策略为 `Restricted`，用 `powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1` 调用。

## 测试

```powershell
.\scripts\test.ps1
node frontend/prop-links.test.cjs
node frontend/batch-remove.test.cjs
node frontend/frontend-fixes.test.cjs
```

`test.ps1` 同样会自动准备 vendor 与补丁。注意主程序包用 `go:embed` 嵌入 `frontend/dist`，单独跑 `go vet ./...` 前需先构建一次前端。

## 源码结构

- `main.go` — Wails 桌面入口与全局拖拽支持
- `internal/core/` — 纯 Go 核心引擎（无 GUI 依赖）
- `internal/app/` — Wails 服务绑定与任务调度
- `cmd/plugins/` — 三星 / 华为 / OPPO 独立插件
- `frontend/` — TypeScript + Vite 前端界面
- `scripts/` — 环境、依赖准备、测试与构建脚本
- `patches/` — 对 Go 依赖的本地补丁，构建时自动应用到 vendor
- `vendor/`、`.toolchain/`、`frontend/node_modules/`、`frontend/dist/` — 本地生成，不进仓库；`.toolchain/` 是可选的便携工具链，存在时脚本优先使用

## 许可证

本项目源码以 [GPL-3.0](LICENSE) 发布。内嵌第三方工具与依赖的许可证见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
