# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.6.4] - 2026-12-26

### Added
- **关闭最小化到系统托盘与后台持续运行**：
  - **纯 Go 原生 Windows 系统托盘**：基于 Windows `Shell_NotifyIconW` 实现零 CGO 系统托盘图标，支持 `explorer.exe` 重启后自动重建图标（`TaskbarCreated`）；悬停提示实时显示空闲状态或后台运行中的任务数量、阶段与进度百分比；单击/双击托盘图标恢复主窗口，右键菜单提供状态栏、「显示主窗口」、「隐藏到系统托盘」、「检查更新」、「打开程序数据目录」与「完全退出 OmniForge」。
  - **关闭按钮行为可配（设置 → 窗口关闭与系统托盘）**：支持三选一——「最小化到托盘（默认）」、「每次询问（含“记住我的选择”复选框）」或「直接退出」；顶栏右侧新增一键「最小化到托盘」快捷图标按钮。
  - **后台任务退出保护与完成提醒**：开启「有后台任务运行时退出前二次确认」后，无论设为直接退出还是从托盘点击退出，若队列中仍有运行/排队中的解包、回打包或移植任务，均先弹出确认框列出活动任务并建议隐藏到托盘安全跑完；窗口隐藏在托盘期间，任务完成或失败自动弹出 Windows 托盘气泡通知，点击通知直达主窗口；原地自动更新退出时自动放行，不会被托盘拦截。
  - **单实例无缝唤醒托盘窗口**：程序隐藏到系统托盘后，再次双击 `OmniForge.exe` 将直接恢复并置前已有窗口，不再弹出阻塞式提示框。

## [1.6.3] - 2026-12-26

### Improved
- **顶部浮动横幅通知（手机下拉式 Toast）**：将程序通知宿主移出页面滚动容器，改为视口顶部居中固定浮动层，支持从顶部滑入弹出；普通成功/提示通知在 4.8 秒后自动收起（鼠标悬停时暂停计时），错误通知与更新/重启提示保持常驻直至手动关闭，无需再手动滚动页面回顶部查看。

### Fixed
- **空项目与未配置状态前置条件完整性校验**：
  - **可视化移植看板**：重构 22 类卡片的运行前校验与执行前置门禁。空白看板（0 张启用卡片）立即同步拒绝运行并提示错误；外部文件、分区取舍、Prop 冲突、特性开关、文件补丁、fstab、VINTF、SELinux、应用精简、发布说明等卡片在未配置源路径、无差异规则、未勾选任何修补项或未填写任何内容时均明确报错，不再出现空看板点击按钮仍显示绿勾「已完成」的虚假成功；校验发现阻断错误时以错误横幅提醒，空看板禁用配方分享/导出按钮。
  - **核心后端前置保护**：`ScanWorkTreeResources` / `ReplaceWorkTree*` / `StripRedundantOdex` / `ExportDebloatChecklist` / `QueryDiskSpace` / `BrowsePartition` / `ExtractSuperPartition` / `GeneratePayloadStructure` / `DownloadUpdate` / `MatchSchemes` / `ScanPortingFstab` / `ScanPortingVintf` 统一拦截空路径与空参数，杜绝空字符串退化为扫描当前工作目录（`.`）；设备日志分析与筛选导出、应用日志导出、工程留痕导出均在 0 条记录时直接拒绝，不再弹出保存框或写出 0 字节空文件；`PatchFstabInDir` 拒绝全未勾选的空操作；批量解包/转换全部失败、方案管线全步骤被跳过（0 步执行）或解包步骤缺少输入包时直接报错；取消词典导入不再误报「已导入并保存」；移除不存在的 AVB 密钥返回未找到错误。
  - **主工作台空状态交互禁用与提示**：设置页无待清理数据时禁用「执行清理」，修复更新安装弹窗按钮动作名错误；设备日志页 0 条日志时禁用分析、重新翻译与导出按钮；断点列表 0 条已完成记录时禁用「清理已完成」；双包对比双路径均为空时禁用「互换」；哈希库 0 条记录时禁用「导出 JSON」；ROM 识别、属性新增、译文测试等空输入给出明确提示；`fstab` 0 行变更不再误报已生成 `.bak` 备份。

## [1.6.2] - 2026-12-26

### Fixed
- **可视化移植看板全链路真实执行与安全修复**：
  - 补全外部文件写入、特性开关 XML 写回、离线 Root 注入、Super 重组与 AVB 重签 5 张卡片的真实底层执行逻辑；导出汇总镜像严格遵循「分区取舍」决策并优先采用上游修改产物、按分区去重，避免供体/底包同名 `.img` 相互覆盖或重复刷写。
  - 卡刷包导出前自动检测 Android Sparse 镜像并转为 Raw，防止 `dd` 将稀疏头直接写入块设备导致分区损坏；修复小米线刷包在看板内点击「解包建工程」仅做内存预览未落盘的问题。
  - 修复分享配方未剥离 `files` 外部文件绝对路径以及 `superKey` / 密钥路径的问题；修复多分区 `build.prop` 分组撞车（`etc/build.prop`）、Debloat 直接删除模式目录快照无法回滚、运行中后台保存覆盖并发编辑、「打开产物」按钮无响应、搜索框中文 IME 合成被打断、切换看板丢失未落盘防抖编辑/串联旧分享缓存，以及 Prop/特性列表硬截断 100 条无法展开的问题。
- **核心引擎安全与可靠性修复**：
  - 脱敏 `executil` 运行日志与诊断包中 APatch `-S` / `--superkey` 等敏感密钥参数，防止诊断包泄露明文 SuperKey。
  - 补齐 GApps 模块模式 ZIP 缺失的 `META-INF/com/google/android/update-binary`、`updater-script` 与 `customize.sh`，确保 Magisk / KernelSU / APatch 可正常刷入。
  - 修复 `pluginhost` 并发排空 `StdoutPipe` 与 `cmd.Wait()` 的竞态问题；修复运行数据清理误删线刷包工程基线及便携目录搬家未同步迁移工程基线的问题；修复 `boot.img` 回打包夹带 `fstab.*.bak` 且静默忽略 manifest 读取错误的问题；修复线刷包工程二次穿透解包 Super 因目录冲突失败的问题；支持方案目录读取 `.yml` 并在迁移包导入后保留当前工程层覆盖。
- **主工作台前端与 UX 修复**：
  - 修复在应用日志页导出诊断包失败时弹窗永久锁死界面的问题；修复 Boot / Vendor_Boot 切换或解包后 `cmdline` / `bootconfig` 状态不同步可能误清空 `cmdline` 的风险，并支持直接回打包拖入的外部 Boot / Vendor_Boot 工作目录及同步勾选 `bootconfig` 覆盖框。
  - 修复残留锚点劫持「检查 AVB」跳转、离线时已校验待安装更新包被隐藏、ADB 包审计模块生成完成后不刷新结果卡片、切换/拔出 ADB 设备残留旧设备数据、切换工作树残留 `fstab` 列表或自定义输出文件名、「定位底层日志」未重置模块与正则过滤、有新版提示时顶栏任务进度胶囊停止局部刷新、词典删除失败按钮永久禁用，以及快捷搜索下拉框宽度过窄和 3 步进度条 4 列网格错位问题。

## [1.6.1] - 2026-12-26

### Fixed
- **卡刷包导出改为可执行安装器**：修复此前移植看板导出的卡刷包中 `update-binary` 为占位脚本、刷入后未执行实际分区写入的问题。现移除无执行者的 `updater-script`，改为生成 AnyKernel 风格的 `#!/sbin/sh` 安装脚本（`META-INF/com/google/android/update-binary`），完整支持 Recovery `ui_print` 进度与大小提示、解压 `images/` 校验、A/B 槽位检测（`super` 无后缀，其余分区优先匹配当前槽位后缀再回退无后缀）、逐分区 `dd` 写入以及失败即停并列出已刷分区清单（需 TWRP / OrangeFox 等第三方 Recovery 刷入，官方 Recovery 不支持）。
- **线刷包导出脚本 A/B 槽位支持**：完善 `ExportFastbootFolder` 生成的 `flash_all.bat` 与 `flash_all.sh`，默认刷入当前活动槽位，支持传入 `a` / `b` / `all` 参数切换目标槽位，并确保 `super` 分区不附加槽位后缀。

## [1.6.0] - 2026-12-26

### Added
- **可视化移植看板（一级页面「移植」）**：
  - **四列自由编排骨架**：输入 / 决策 / 修改 / 输出四列布局，MD3 深色工作台同源配色，支持多看板标签页、卡片增删、列内拖动排序与跨列移动、启用/跳过开关、右侧详情抽屉、撤销/重做、多看板 JSON 持久化（`OmniForge_Data/porting-boards/`，程序更新与清理均完整保留）与 150% DPI 窄窗口横向滚动。
  - **输入与决策卡片**：导入供体包、目标底包、GSI 镜像（自动读取架构与 A/B 类型）、已有工程、外部文件；分区取舍双栏对照（默认策略一键填充 + 实时 `super` 空间估算，超限标红）；按文件分组的 `prop` 冲突双栏合并（默认规则、搜索与批量套用）；XML 特性开关差异勾选。
  - **修改、输出与执行引擎**：文件补丁（支持从供体复制/外部复制/文本替换/写文本/删除及单项文件回滚）、`fstab` 对齐、VINTF manifest/matrix 对照合并、SELinux permissive 与策略补丁、应用精简、Root 注入、自定义脚本；`super` 重组、AVB 重签以及线刷包 / 卡刷包 / DSU 包 / 分区镜像四种独立导出卡；支持单卡运行、顺序执行、失败停步续跑、运行前配置完整性检查与每步执行前快照回滚（不删除用户外部文件）。
  - **模板、可分享配方与发布说明**：内置同品牌跨机型 / 跨品牌官改 / GSI 通刷 / 空白四套初始模板；便携配方自动剔除本地绝对路径与固件本体，支持版本号自动递增与变更日志、JSON 文件、`OMNIFORGE-PORT-V1:...` 分享码、Canvas 分享图 PNG（四列缩略图 + 纯 TS 生成的可扫码二维码）、单卡导入导出以及导入前差异预览（Fork 为独立看板）；发布说明生成卡支持硬件点亮清单勾选与已知问题一键生成社区发帖 Markdown。
  - **效率与排障打磨**：新增看板卡片搜索高亮、常用卡片组合收藏与一键插入、失败卡一键定位及底部可折叠移植运行日志面板（点击日志行直达对应卡片）。

## [1.5.2] - 2026-12-26

### Fixed
- **EROFS 安全映射回打包与对账**：修复 `erofslab` 在含 Windows 特殊文件名/大小写冲突的 EROFS 分区（含跨文件系统 ext4→EROFS）回打包与解回校验时遗漏 `HostPathMap` 路径还原的问题；同时修复 `winpath.go` 在同目录碰撞数超过 9 时产出 Windows 非法字符的问题。
- **原地更新两阶段确认与断电恢复**：将更新确认与旧备份清理延后至 `Service.Startup()`（WebView2 桌面窗口就绪后）执行，避免启动 GUI 阶段崩溃导致无法回滚；修复 `replaced` 阶段断电恢复时无法替换运行中 `OmniForge.exe` 的问题（NTFS 下先重命名运行中 exe 为 `.broken` 再归位旧版）；修正中断恢复日志字段及 PowerShell 5.1 退出码句柄缓存，移除 Atom 源不匹配时的错误回退。
- **便携文件夹搬家工程重定位**：移动整个程序文件夹后，启动时自动重定位 `OmniForge_Data` 内的 `project-state`（含 `.ctx` 分区上下文）、`project-outputs` 与 `fastboot-projects` 注册表，确保已有解包工程与线刷包工程无需重建即可继续编辑与回打包（绝不改动外部自定义路径）。
- **清理、迁移、重名与出厂重置一致性**：一键清理保护已下载/已校验待安装的更新包并纳管过期配置备份（`migration-backup-*` / `settings.yaml.bak-*`）；修复目录名含小数点时 `ResolveUniqueOutputPath` 错误拆分扩展名的问题；迁移包导入增加后台任务并发拦截、自动补全 `.zip` 后缀与缺失外部目录提醒；更新下载增加并发防重入；统一 `ExtractSuperPartitionsBatch` 接入 `OF-1007` 磁盘空间差额校验；恢复出厂设置同步清空内存更新状态与占用统计。
- **桌面体验与代理优化**：修正单实例重复启动先提示、点确定后再切回已有窗口的焦点顺序；设置页更新下载进度条支持实时局部刷新；切换进设置页自动刷新运行数据占用统计；启动恢复/回滚/搬家提示独立展示防止被普通通知覆盖；Windows 系统代理支持仅配置 `socks=` / `socks5=` 回退。

## [1.5.1] - 2026-12-25

### Added
- **单实例保护与更新前探测**：按 `OmniForge_Data` 路径加 Windows 命名互斥锁，重复启动时唤醒已有窗口并提示退出；更新下载前预检安装目录写权限与 3 倍包体剩余磁盘空间，替换前检测其他实例或插件进程占用。
- **更新状态机与崩溃/杀软回滚**：引入 `update_state.json` 阶段持久化与 `.old` 改名替换机制，替换前将 `settings.yaml` 与 `schemes/` 备份到 `OmniForge_Data/update-backup/`；文件被占用/杀软锁定时有限重试并给出杀软隔离区提示；中断或新版首次启动崩溃时自动回滚完整旧版与旧配置。
- **配置自愈、路径重定位与迁移包**：`settings.yaml` 损坏时自动备份为 `settings.yaml.bak-<时间戳>` 并恢复默认启动；损坏的单个方案/配方自动跳过并提示；搬移整个文件夹后自动将原 `OmniForge_Data` 内的绝对路径重定位至当前目录；设置页新增「导出/导入配置迁移包」。
- **Windows 文件名雷区可逆映射与长路径清单**：对 ext4 / EROFS 镜像中的大小写冲突（`Foo.so`/`foo.so`）、Windows 保留名（`CON`/`PRN`/`AUX`/`NUL`/`COM1`/`LPT1`）、尾随点/空格与非法字符（`<>:"|?*`）在解包时做可逆转义并记入 `fsctx`，回打包时还原原始 POSIX 路径；在 Windows 资源清单中嵌入 `longPathAware` 与 `PerMonitorV2` DPI 声明。
- **空间预估、重名保护与源文件 I/O 诊断**：payload、super、ext4、EROFS、线刷包开工前估算所需空间并报告缺口；导出成品遇同名时自动追加 `-2`/`-3` 后缀禁止静默覆盖；源文件被占用或移动设备断开时报错写清文件名与阶段。
- **WebView2 启动检测与运行数据清理**：启动前检测 Microsoft Edge WebView2 运行时，缺失时给出中文提示与微软官方下载链接；调整默认窗口尺寸以适配 150% DPI 缩放；设置页新增 `OmniForge_Data` 各可清理子目录（日志、设备日志、报告、历史断点、更新缓存）占用统计与一键安全清理。

### Changed
- 检查更新优先走 GitHub `releases/latest` 重定向与 `releases.atom`（不消耗 GitHub REST API 额度），并自动读取 Windows 系统代理；本地开发构建（`0.0.0-dev+...`）默认跳过更新检查。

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
