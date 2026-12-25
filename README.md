# OmniForge

Windows 11（x64）安卓固件拆解、编辑、预检、AVB 签名与打包桌面工作台（Go + Wails v2 + TypeScript）。

## 快速开始

1. 到 [Releases](https://github.com/asny374/OmniForge/releases) 下载 `OmniForge-v*-win-x64.zip` 并解压。下载后可用 `SHA256SUMS.txt` 核对 zip 哈希。
2. 保持 `plugins\` 目录与 `OmniForge.exe` 同级，直接运行 `OmniForge.exe`。程序运行时会在同级目录生成 `OmniForge_Data\` 保存配置、日志与工程状态。
3. 基本流程：导入整包或单分区镜像 → 解包与编辑 → 运行预检并查看报告 → 将成品导出到新目录。
4. 修改和刷机前请保留原始固件包备份。

## 界面预览

<!-- 待补齐 3 张脱敏演示截图（放入 docs/images/ 后取消下方注释）：
![工作台总览](docs/images/workbench-overview.png)
![分区编辑与预检报告](docs/images/partition-edit-preflight.png)
![厂商插件页](docs/images/vendor-plugins.png)
-->

## 功能

- **固件包处理**：小米线刷包（TGZ / ZIP）、`payload.bin` 提取与结构生成、远程 URL 单分区直提（HTTP Range）、`sdat` 转换、双包差异对比
- **镜像与分区**：`super` 动态分区、`boot` / `vendor_boot`、`fstab` 修补、镜像分段、`sparse` 转换
- **文件系统**：`ext4` / `EROFS` 可浏览、编辑与回打包，`F2FS` 只读体检与提取
- **系统定制与批量操作**：`prop` 编辑、预装精简、通用模块导出、离线 Root 注入、开机动画/字体等语义编辑、修改配方与批量重放
- **校验与签名**：AVB 离线重签与 P1–P8 预检
- **厂商插件**：三星 Odin、华为 `UPDATE.APP`（只读提取）、OPPO `OFP` / `OPS` / `OZIP`
- **工作流与排障**：方案管线、断点续做、ADB 设备日志、诊断包导出

具体支持范围和实测记录见[兼容表](docs/compatibility.md)。

## 支持范围与限制

- 仅支持 Windows 11 x64。
- F2FS 仅支持只读体检与提取，不支持编辑和回打包。
- 生成的 `payload.bin` 没有厂商 release-key 签名，官方 Recovery 和系统更新器不会接受，不能作为官方可刷 OTA 包使用。
- `OZIP` 仅支持只读解密提取，不做官方加密回打包；华为 `UPDATE.APP` 插件仅支持只读体检与提取，不支持回打包。
- 预检通过不等于真机一定能开机，设备信任公钥、ARB/回滚值和厂商校验仍需自行确认。
- 插件是本机 `.exe` 程序，与主程序同权限，扫描时会被启动探测，只能放入可信插件。
- 程序未做代码签名，SmartScreen 拦截时点「更多信息 → 仍要运行」。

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

### 版本号注入

正式构建通过 `-Version` 注入版本号（支持 `v` 前缀，脚本会自动去掉 `v`）：

```powershell
.\scripts\build.ps1 -Version 1.4.2
```

不传 `-Version` 时，若当前 `HEAD` 存在版本 tag 则使用该 tag；否则显示 `0.0.0-dev+<短提交号>`（无 Git 信息时为 `0.0.0-dev`）。界面、日志和诊断包统一使用同一个注入版本。

> 若 PowerShell 执行策略为 `Restricted`，用 `powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1` 调用。

## 测试

```powershell
.\scripts\test.ps1
node frontend/prop-links.test.cjs
node frontend/batch-remove.test.cjs
node frontend/frontend-fixes.test.cjs
```

`test.ps1` 同样会自动准备 vendor 与补丁。运行前端测试前需确保 `frontend` 已执行 `npm ci`。主程序包用 `go:embed` 嵌入 `frontend/dist`，单独跑 `go vet ./...` 前需先构建一次前端。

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
