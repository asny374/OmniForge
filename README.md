# OmniForge

OmniForge 可以解包、修改、打包安卓固件。

Windows 11（x64）安卓固件拆解、编辑、AVB 签名与打包桌面工作台（Go + Wails v2 + TypeScript）。

## 快速开始

1. 到 [Releases](https://github.com/asny374/OmniForge/releases) 下载 `OmniForge-v*-win-x64.zip` 并解压。下载后可用 `SHA256SUMS.txt` 核对 zip 哈希。
2. 保持 `plugins\` 目录与 `OmniForge.exe` 同级，直接运行 `OmniForge.exe`。程序运行时会在同级目录生成 `OmniForge_Data\` 保存配置、日志与工程状态。
3. 基本流程：导入整包或单分区镜像 → 解包与编辑 → 将成品导出到新目录。
4. 修改和刷机前请保留原始固件包备份。

## 更新与数据

- **自动更新保留数据**：在「设置 → 程序版本与检查更新」中可查询新版并一键更新。更新前会先校验安装目录写权限与剩余磁盘空间，下载后强制核对 `SHA256SUMS.txt` 并校验包内结构；替换时**仅更新当前目录的 `OmniForge.exe` 与内置 `plugins\`**，完全保留 `OmniForge_Data\`（设置、工程、AVB 密钥库、方案/配方、日志与用户自定义插件）及外部工程目录。若替换被杀软拦截或新版启动异常，会自动回滚旧版本并恢复更新前的设置与方案备份。
- **手动更新方法**：先完全退出 OmniForge，将新版 zip 里的 `OmniForge.exe` 和 `plugins\` 覆盖到当前程序目录，**保留 `OmniForge_Data\` 不要删除或覆盖**。
- **目录搬移与跨机迁移**：直接搬移整个程序文件夹后，原指向旧 `OmniForge_Data\` 的工程、日志与工具目录会在启动时自动重定位（用户显式改到外部目录的路径保持不变）；换机或重装可在设置页使用「导出迁移包 / 导入迁移包」迁移配置、方案与配方。
- **数据自愈与清理**：若 `settings.yaml` 损坏会自动备份为 `settings.yaml.bak-<时间戳>` 并以默认设置启动；设置页提供 `OmniForge_Data` 日志/报告/历史断点等缓存占用统计与一键安全清理，不会删除工程、方案、配方、设置和自定义插件。

## 功能

- **固件包处理**：小米线刷包（TGZ / ZIP）、`payload.bin` 提取与结构生成、远程 URL 单分区直提（HTTP Range）、`sdat` 转换、双包差异对比
- **可视化移植看板**：四列自由编排（输入 / 决策 / 修改 / 输出）、同品牌/跨品牌/GSI/空白模板、分区取舍与实时 `super` 空间估算、Prop 冲突合并与特性开关、文件补丁/fstab/VINTF/SELinux/精简/Root/自定义脚本、单卡执行与快照回滚、可分享配方（JSON / 分享码 / 带二维码分享图 / 差异预览 / 单卡导入导出）、硬件点亮清单与发布说明生成
- **镜像与分区**：`super` 动态分区、`boot` / `vendor_boot`、`fstab` 修补、镜像分段、`sparse` 转换
- **文件系统**：`ext4` / `EROFS` 可浏览、编辑与回打包，`F2FS` 只读体检与提取
- **系统定制与批量操作**：`prop` 编辑、预装精简、通用模块导出、离线 Root 注入、开机动画/字体等语义编辑、修改配方与批量重放
- **AVB 签名**：AVB 离线重签、摘要同步与信任锚核对
- **厂商插件**：三星 Odin、华为 `UPDATE.APP`（只读提取）、OPPO `OFP` / `OPS` / `OZIP`
- **工作流与排障**：方案管线、断点续做、ADB 设备日志、诊断包导出、在线检查更新与原地安全替换

## 可视化移植看板

导航栏「移植」页提供四列自由编排看板（**输入 → 决策 → 修改 → 输出**），用于组织固件移植步骤：

- **非固定流程**：执行顺序等于「列顺序 × 列内卡片顺序」。卡片支持自由增删、拖动排序、跨列移动、单独运行、单独跳过与撤销/重做，不做隐藏依赖推断；运行中失败会停在对应卡，修好后可从该卡继续，每步自动留快照支持整卡或单项文件回滚（不删除用户外部文件）。
- **四套初始模板**：内置「同品牌跨机型」「跨品牌官改」「GSI 通刷」「空白看板」模板，载入后与自建看板完全相同，可任意增删改。
- **输入与决策**：支持导入供体包、目标底包、GSI 镜像、已有工程与外部文件；提供分区取舍双栏对照表（实时计算 `super` 空间，超限标红）、按文件分组的 `prop` 冲突双栏勾选与默认规则、XML 特性开关差异勾选。
- **修改与输出**：包含文件补丁（支持单项回滚）、`fstab` 对齐、VINTF 处理、SELinux 配置、应用精简、Root 注入、自定义脚本、`super` 重组、AVB 重签，以及线刷包 / 卡刷包 / DSU 包 / 分区镜像四种独立导出卡与发布说明生成卡（硬件点亮清单勾选 + 已知问题一键生成 Markdown）。
- **配方分享与复现**：看板保存在 `OmniForge_Data\porting-boards\`（程序更新时完整保留）。导出配方会自动剔除本机绝对路径与固件本体，支持 JSON 文件、`OMNIFORGE-PORT-V1:...` 分享码文本、带看板缩略图与二维码的分享图 PNG 以及单卡导出；导入支持文件、拖放与粘贴文本，导入前预览差异，确认后作为独立副本（Fork）载入。

## 界面预览

![工作台总览](docs/images/overview.png)

![移植看板](docs/images/porting-board.png)

![整包与 OTA](docs/images/package-ota.png)

![分区与 Super](docs/images/partitions-super.png)

![改包与注入](docs/images/edit-inject.png)

![AVB 签名](docs/images/avb-signing.png)

![厂商插件](docs/images/vendor-plugins.png)

![ADB 设备日志](docs/images/adb-logs.png)

![自动化方案](docs/images/automation.png)

## 能力边界

- 生成的 `payload.bin` 为结构包，未做厂商签名。
- 移植看板导出的卡刷包内置 shell 格式 `update-binary` 安装脚本，需使用 TWRP / OrangeFox 等第三方 Recovery 刷入，官方 Recovery 不支持。
- `OZIP` 支持解密提取；暂不支持回打包为 `OZIP`，修改后以分区镜像形式导出。华为 `UPDATE.APP` 支持只读体检与提取，暂不支持回打包。
- `F2FS` 仅支持只读体检与提取。仅支持 Windows 11 x64。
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
