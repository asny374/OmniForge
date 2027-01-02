# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.1.1] - 2027-01-02

### Changed
- 依赖小版本同步升级：`github.com/wailsapp/wails/v2`（`v2.17.4 → v2.17.7`）、前端 `vite`（`8.4.5 → 8.4.6`），并验证 5 份本地 `patches/*.patch` 干净应用。

### Fixed
- **源码深度审计 28 项缺陷全量修复**：
  - **Core 安全与正确性（P0/P1）**：
    - `ext4 shared_blocks`（REQ-03）：移除无 `e2fsprogs` 时盲清超级块 `0x4000` 标志位的危险回退，改为 fail-closed；支持 Sparse ext4 源镜像自动解稀疏、修正 Windows Cygwin `e2fsck` 退出码位移（`256 -> 1`）并增加解除后 `e2fsck -fn` 只读校验、同路径防覆盖、唯一临时文件与安全 swap 替换；修复 `ComputeExt4InventoryDigest` 吞错并纳入符号链接与 mode/uid/gid。
    - EROFS 压缩算法与跨 FS（REQ-03）：行首锚定匹配内核 `CONFIG_EROFS_FS_ZIP_*=[ym]`、移除 `.ko` 文件名误判、严格正则校验显式 `-z` 参数，并让跨文件系统转 EROFS 走显式算法校验而非静默默认 `lz4hc,9`。
    - `fstab` 修补与一致性（REQ-03）：扩充 EROFS 不兼容挂载标志表（含 `inlinecrypt`/`nodelalloc`/`quota`/`commit=` 等）、避免双行 `ext4+erofs` 转换重复写入 `erofs`、支持 Android 10+ System-as-Root `/` 挂载点映射至 `system`。
    - `vendor_boot` 预算与回打包（REQ-07）：统一 `RepackVendorBootFromDir` 与 `InspectVendorBootBudget` 复用同一实盘 CPIO/DTB/bootconfig 组装路径与页对齐容量计算，增加 `resolveWorkSubpath` 防路径穿越。
    - Prop 覆盖链与一致性（REQ-04）：修正 `default.prop < build.prop` 及 ramdisk 加载优先级、`EnsureSafeTarget` 符号链接防护、阻断 `\r\n\x00` Prop 注入，将快照迁至工作树外（`.internal/snapshots/propedit`）并支持多文件写失败自动回滚。
    - VINTF / HAL 对齐（REQ-05）：剥离 XML 注释、支持单双引号与历史 FCM 矩阵过滤、支持 `<regex-instance>` 与版本范围匹配、多 `<interface>` 块精确只改目标接口、写入失败经 `RevertPending` 回滚，统一使用真实 LCS Unified Diff。
    - SELinux Enforcing 闭环（REQ-01）：支持 CIL `typeattributeset` 与 `.te` 集合/排除式 `neverallow` 静态检测、合并去重同三元组多行并兼容 `self`、将快照迁至工作树外（`.internal/snapshots/selinux`）、Treble 多 `.cil` 协同传参给 `secilc`（禁止将 `.cil`/`.te` 误喂 `checkpolicy`/`sepolicy-analyze`）、`BuildEnforcingModeSwitchDiff` 跳过注释行并覆盖 `system/system/build.prop` 等路径。
    - 兼容性预检（REQ-02）：基于实证判定 `DynamicPartitions`、修正 Virtual A/B `super` 预算双倍计费、排除 `LP_PARTITION_ATTR_DISABLED`、读取真实 `avb.Footer` 偏移并跳过符号链接。
    - 大任务可观测性（REQ-12）：`taskqueue` 节流 `ReadMemStats`、去重抖动采样、断流续读时同步 seek 输出句柄、所有终态统一记录 `PeakRSSBytes`，并将 `ReportBytes` 接入真实 `super` / `payload` 大流提取路径。
    - 隐私脱敏（REQ-11）：新增压缩 IPv6（`netip.ParseAddr` 严格校验）、保留 ROM 四段版本号（如 `14.0.8.0.TMNCNXM` / `OS2.0.102.0`）与 OID、支持 `getprop` 方括号/JSON 引号/下划线键/全行 SSID；修复诊断包与反馈包预览遗漏磁盘日志与设备日志计数、脱敏用户粘贴在反馈正文中的敏感信息，并修复大日志尾部 seek 切半行漏脱敏。
    - 发布说明、刷法模板、快照与配置迁移：增强 `StripLocalPaths`（支持正斜杠/UNC/带空格引号/macOS `/Volumes`）、跳过禁用卡片与符号链接、限制交互哈希体积；修正 A/B `dtbo_a`/`lk_a`/`preloader_a`、分离 `super.img` 与 `fastbootd` 注释段、TWRP `update-binary` 赋予 `0755` 权限与原子写入；修复设置/迁移包 5 项外部工具路径归一化/重定位、失败回滚、同 stem `.yaml`/`.yml` 去重；`snapshot.go` 改为按允许根目录校验以兼容 OS 联接点工作区；`ApplyPropDecisions`/`ApplyVintfMerge`/`CardModifySELinux`/`CardModifyDebloat` 补齐 `safepath` 校验；`knowledge.All()` 深拷贝切片；修补 3 处断裂文档注释与 6 处 `[:12]` 越界隐患。
  - **应用编排安全、并发锁与绑定守护（`internal/app/`）**：
    - REQ-08 强制在 `prepareSchemePipelineLocked` 与 `RunSchemeBatchFoldersConfirmed` 校验 `ApprovedCommandHashes`（含 `when`/`filter` 上下文、固定批量 YAML 防止并发篡改、禁止 inline YAML 伪造 `meta.source: builtin`），`ResumeTaskWithCommandConfirmation` 改为先占锁校验再写盘并原子续做，`resumeSchemeCheckpoint` 检查失败时 fail-closed。
    - 补齐 `ApplyPortingVintfPatch`/`ApplySELinuxEnforcingPatch`/`ApplyPropConsistencyAlign`/`UnshareExt4SharedBlocks`/`RunBoardCompatPreflight`/`AutofillStructuredReleaseNotes` 锁保护，`porting_presets.go` 写操作升级为 `workspaceMu.Lock()`，`RollbackPortingSnapshot` 加 30s 锁超时并重取最新看板 Revision，`CardOutputSuper` 按规范有序批量加锁消除嵌套锁死锁隐患，检查点 ID 增加单调原子序号。
    - `bindings_parity_test.go` 清理过期 allowlist 并对未绑定导出 RPC 强制报错。
  - **前端契约、交互与状态卫生（`frontend/src/`）**：
    - 修正 `SELinuxEvaluatedCandidate` / `SELinuxEnforcingRequest` / `TaskCheckpoint` / `VendorBootRepackResult` / `ErofsRepackOptions` TS 类型与 Go JSON 对齐；统一 `formatTaskProgressMeta` 使进度条、底部栏与原位刷新不再抹掉字节速率/ETA/RSS。
    - 接线 `ResumeTaskWithCommandConfirmation` 至断点续做按钮；批量方案传递 `approvedCommandHashes` 并在编辑器有未保存修改时阻断；`Escape` 与遮罩点击可关闭命令确认与预设弹窗；诊断包导出弹窗展示 `redactionHits`，反馈弹窗取消附带日志时隐藏日志脱敏预检行。
    - `Ctrl+K` 快速搜索直搜知识库症状-修法条目；SELinux Enforcing 卡片常驻显示以便随时预览只读切换 Diff，并补齐输入变更失效、原始 AVC 样本透传与动作预览；修复 Prop 覆盖链过滤原位更新（不再丢失输入框焦点/IME）并补齐 `manual` 模式与准确锚点；修复 `vendor_boot` 自动预算检查与告警展示、fstab 空映射提示/计数/清空、EROFS 探测后保留预设选项、`shared_blocks` 防原位覆盖、`settings.ts` 全部「前往 Release」按钮绑定、切换看板/工作树/恢复出厂设置时清理全部 Phase 1–4 残留状态、`esc()` 转义单引号及剪贴板异常兜底。

## [2.1.0] - 2027-01-02

### Added
- **第 4 阶段专业功能与工程化落地（REQ-10 / REQ-12 / E3 / E4）**：
  - **REQ-10（导出 / 刷法模板）**：按 A/B、动态分区与平台（通用 / MTK / 高通）生成纯命令与占位符（`${super}`、`${vbmeta_system}` 等）的 fastboot/fastbootd 脚本（`.bat`/`.sh`）及 TWRP 卡刷骨架 ZIP（`META-INF/com/google/android/update-binary` + `updater-script`），不含教学文案。
  - **REQ-12（大任务可观测性）**：为 `taskqueue` 新增 10 秒滑动窗口速率/ETA 跟踪器（`ProcessedBytes`、`TotalBytes`、`BytesPerSec`、`ETASeconds`、`PeakRSSBytes`），任务结束日志自动记录峰值内存与耗时；检查点支持 `processedOffset` 偏移持久化与 `CopyStreamResumable` 断点续读，并完成 4 GiB 模拟流单测验收。
  - **E3（Wails 绑定一致性守护）**：新增 `internal/app/bindings_parity_test.go`，利用 Go AST 自动核对 `internal/app` 全部导出 RPC 方法与 `frontend/src/bridge/backend.ts` 中 `WailsServiceBinding` 的方法名与参数个数，消除 300+ 绑定手工维护漂移风险。
  - **E4（巨型源文件拆分）**：按职责零改动拆分 `internal/core/porting/ops.go`（→ `ops.go` / `ops_patch.go` / `ops_vintf.go` / `ops_export.go`）、`internal/app/scheme_runner.go`（→ `scheme_runner.go` / `scheme_exec_steps.go` / `scheme_helpers.go`）与 `internal/app/porting_runner.go`（→ `porting_runner.go` / `porting_card_exec.go` / `porting_runner_helpers.go`）。
- **第 3 阶段专业功能落地（REQ-05 / REQ-06 / REQ-08 / REQ-09 / REQ-11）**：
  - **REQ-05（VINTF / HAL 对齐 Diff）**：按 `(interface, instance, version, format)` 对齐供体与底包的 `manifest*.xml` / `compatibility_matrix*.xml`，标记 framework matrix 必需但目标缺失项、版本差异、仅供体/仅底包项；支持文件名/interface 过滤与最小 XML 文本 Diff（保留命名空间与属性顺序），写入前自动创建快照。
  - **REQ-06（症状-修法只读检索库）**：内置 13 条可检索移植经验索引（涵盖 `ro.product.mod_device`/5G-A、FOD 偏移、自动亮度曲线、`audio_policy_configuration.xml` 重复、HyperOS 强开 ADB、`/proc/bootprof` 触摸延迟、AOD/通知等），区分 `verified` / `unverified` / `存疑` 置信度，默认折叠且不主动弹窗，支持一键复制 Markdown 及点击检查项直达。
  - **REQ-08（方案/配方来源与结构化命令确认）**：方案与配方持久化 `source`（`builtin` / `user` / `imported`）与 `sourceHash` 并展示来源徽标；`InspectSchemeRunCommandsDetailed` 返回结构化命令表（含模板变量与示例展开、工作目录、命令哈希）；前端用结构化确认弹窗替代 `window.confirm`，同会话按 `(schemeHash, cmdHash)` 记住确认；断点续做校验 `approvedCommandHashes`，旧版未确认断点自动要求重新确认。
  - **REQ-09（结构化发布说明）**：固定 11 项专业字段支持从看板/预检/产物自动填充，缺失项以 `[缺失]` 列入非阻断导出前检查清单（支持跳转对应卡片或跳过），导出 Markdown + JSON 并自动剥离本地绝对路径。
  - **REQ-11（脱敏扩展与隐私默认）**：日志/诊断/反馈导出新增脱敏 `ro.serialno` / `ro.boot.serialno`、IMEI/MEID、IPv4/IPv6、Wi-Fi SSID 与邮箱并在预检界面展示分项命中统计。
- **第 2 阶段专业功能落地（REQ-01 / REQ-03 / REQ-07）**：
  - **REQ-01（SELinux Enforcing 策略闭环）**：新增候选规则评估（`new` / `existing` / `neverallow_conflict` / `indeterminate`）、`allow` / `dontaudit` 动作切换、同 `(source,target,class)` 原位合并替换（多轮执行零重复）、`neverallow` 冲突写入拦截、写入前快照 + `secilc` / `checkpolicy` / `sepolicy-analyze` 校验失败自动回滚、Enforcing 门禁依据清单及只读 Enforcing 切换 Diff 预览（不静默写入）。
  - **REQ-03（EROFS / `shared_blocks` / fstab 可验证修复）**：新增 ext4 `shared_blocks`（`0x4000`）安全解除与前后超级块标志 + 全文件 SHA-256 清单 digest 校验；EROFS 回打包缺失 `-z` 压缩参数时返回含可选算法表的明确报错并支持从内核 config / `.ko` 模块探测来源标注；`fstab` 跨 FS（`ext4 → erofs`）支持自动插入 ext4 回退挂载行及与实际分区 FS 类型一致性校验。
  - **REQ-07（`vendor_boot` 空间预算与超限拦截）**：解析 v3/v4 `vendor_boot` header 与 ramdisk 分片预算，支持手动覆盖分区上限并在勾选「超限禁止回打包」时阻断打包且输出精确超出字节数。
- **第 1 阶段专业功能落地（REQ-02 / REQ-04 / E1 / E2 / §1 减法）**：
  - **REQ-02（底包 / 供体兼容性预检）**：只读提取供体与底包元信息（型号/SDK/安全补丁/Fingerprint/内核/GKI/Boot Header/AVB Boot Props/A/B/Super Group 预算/Payload Full vs Incremental/EROFS 压缩/Fstab），输出 `pass/warn/fail` 依据表与一键复制 Markdown，支持看板输入卡直读。
  - **REQ-04（Prop 覆盖链与机型一致性）**：按 Android 加载顺序（`default` → `vendor` → `system` → `product` → `system_ext` → `odm`）解析全分区 `.prop` 生效值与冲突链，标注 `5G 开关` / `GSI 兼容` / `功能/版本对齐` 规则标签，提供「取底包/取供体/手动」逐文件 unified diff 预览与快照对齐写入。
  - **§1 减法与隐私默认**：首次启动不再自动弹出新手引导（保留顶栏与设置手动入口）；反馈弹窗压缩为行为条目与折叠文件清单；GitHub API 模式新增显式「附带日志上传 Secret Gist」复选框（默认不勾选）；保留启动自动检查更新默认开启。
  - **E1 / E2（CI 强化）**：`.github/workflows/build.yml` 新增 `linux-cross-test` job（Linux 跨平台核心测试 + 8 平台 `sysinfo` 交叉编译矩阵 + 独立 `patches/*.patch` 校验）。

### Fixed
- **复审遗留 4 项修复（BUG-024 ~ BUG-027）**：
  - **BUG-024**：收窄 `sysinfo_unix.go` 构建标签至 `linux || darwin || freebsd || dragonfly`，使 `openbsd` / `netbsd` / `solaris` 回退到 `sysinfo_other.go` 正常编译，并在 CI 中新增 6 平台交叉编译检查。
  - **BUG-025**：迁移包导出改用与导入侧一致的 `replaceFileAtomic`（先移目标至临时备份、替换失败自动还原），避免 rename 失败时丢失旧迁移包。
  - **BUG-026**：`run_command` 确认列表中含 `${...}` 的条目显式标注「含模板变量，运行时将按实际参数展开」；方案断点持久化 `confirmRunCommand`，旧版未确认断点续做时同样受安全确认拦截。
  - **BUG-027**：移除 `internal/core/bootimg/rootinject.go` 中多余的第一次 `resolveSafeOutputPath` 重复调用。

## [2.0.22] - 2027-01-02

### Fixed
- **代码审计 23 项缺陷全部修复（BUG-001 ~ BUG-023）**：
  - **P1（BUG-001）**：SMTP 直发反馈增加全会话 60s 超时与连接强制关闭兜底，服务器无响应时不再永久挂起界面。
  - **P2（BUG-002 / 003 / 004）**：方案管线（单包与批量）包含 `run_command` 时运行前强制展示全部命令行并要求确认，同时限制参数个数与单参数长度（BUG-023）；Windows `.bat/.cmd` 外部工具调用改用 `SysProcAttr.CmdLine` 严格加引号（`cmd.exe /d /s /c`）并拦截 `"` / `%` / 控制字符防止命令注入；非 Windows 平台补齐 `unix.Statfs` 真实磁盘空间查询。
  - **P3（BUG-005 ~ 013）**：修复未附带日志时 Gmail/SMTP 反馈结果文案错误；迁移包导入新增 Windows 大小写/尾随空格句点/保留设备名冲突校验，原子写入改用先备份再替换且导出改用随机临时文件；GitHub API Secret Gist 渠道界面明确提示公开 Issue 可见性；修复反馈 Gist 与插件日志按字节截断切断 UTF-8 中文的问题；规范托盘菜单 `UTF16Ptr` 生命周期（`runtime.KeepAlive`）；`RevealFileInExplorer` 改用 `SysProcAttr.CmdLine` 支持含逗号/空格文件名；单实例聚焦按进程 exe 路径校验避免误激活他程序；精简方案路径归一化改用平台无关反斜杠替换。
  - **P4（BUG-014 ~ 023）**：脱敏器在构造时预编译正则消除重复编译开销；反馈日志包加入唯一文件名后缀并纳入 `data_cleanup` 清理桶；SMTP 读取附件失败明确报错；反馈弹窗关闭与提交成功后立即清空内存中的 Token/SMTP 密码；清理冗余调用/死代码/已弃用 `tar.TypeRegA` 与错误字符串规范；Windows 磁盘与资源管理器调用统一 `ExpandLongPath`；重命名 Wails 补丁文件为 `wails-v2-win-dialog-hresult.patch`；重新下载更新前清除残留 `update_state.json`；更新器 HTTP 客户端禁止 HTTPS → HTTP 降级重定向。

## [2.0.21] - 2027-01-02

### Added
- **问题反馈与功能建议一键提交（GitHub Issues & 作者邮箱 `asny374yx@gmail.com`）**：
  - 顶栏、运行日志工具栏、设置页与 `Ctrl+K` 均新增一键反馈入口，提交前实时预览脱敏日志统计（全部程序日志、用户操作记录、设备日志与任务快照）。
  - **全量日志打包与上传**：自动打包 `LogDir` 内全部历史/当前 `.log` 文件、`user-actions.log`、`ring-entries.json`、`tasks-snapshot.json`、`runtime-env.json` 与近期设备日志至 `OmniForge_Data/feedback/omniforge-feedback-*.zip`（自动脱敏 `%USERPROFILE%` 与密码/Token）。
  - 支持 **GitHub Issues**（浏览器预填 + 资源管理器高亮定位全量日志包；或填个人 GitHub Token 一键 API 直传 Secret Gist 全量日志并创建 Issue）与 **作者邮箱 `asny374yx@gmail.com`**（本机邮件客户端 `mailto:`、Gmail 网页版撰写、或自备发件 SMTP 直发全量日志 `.zip` 附件；Token 与 SMTP 密码绝不落盘或写入日志）。
- **程序日志记录用户操作轨迹（`user_action`）**：
  - 新增后端 `LogUserAction` / `LogUserActionBatch` 与前端全局交互日志采集器，自动记录工作区切换、按钮点击、开关与下拉选项操作（跳过密码/Token 输入框），并在日志查看器新增「👤 仅用户操作」快捷筛选。
- **启动自动检查更新增强**：
  - 新增「发现新版本时主动弹出更新提示框」「后台定时检查频率（关闭 / 6 / 12 / 24 小时）」「跳过此版本」及启动检测待安装更新提醒，支持弹窗一键下载校验并原地安全升级。
- **首次使用 5 步详细介绍引导**：
  - 首次启动自动弹出 5 步交互式新手引导（认识 IDE 四区布局与快捷键 → 整包/OTA/分区导入解包 → 可视化移植看板与 41 条预设库 → 改包/AVB/外部工具链/ADB 日志 → 托盘后台/自动更新/操作日志与一键反馈），支持随时从顶栏「？」按钮或设置页重新打开。

## [2.0.20] - 2027-01-02

### Added
- **可视化移植看板内置方案预设库（41 条独立预设 / 42 个入口，B3 复用 F1）**（均标注「未真机验证」）：
  - 按 A–J 十类提供勾选式预设库（默认全不勾、不强制、不锁流程，不引入预检/兼容表/拦截），插入看板后所有卡片与规则可见、可改、可删，执行走快照并支持回滚。
  - 覆盖跨品牌修复（A1–A5）、GSI 修复（B1–B6，含 B3 别名与 B5 提示模板占位）、Prop/VINTF（C1–C5）、SELinux（D1–D3）、Super/文件系统（E-预1–E-预5）、AVB（F1–F3，含 F2 `boot` AVB2 `AddHashFooter`）、单功能移植与依赖补齐（G1–G3）、Boot/Ramdisk（H1、H3、H4；H2 已源码核实落点在二进制设备树 `dtbo` 而非工作树文本 `fstab`，诚实标为暂不自动支持）、发布与保底导出（I1–I4）以及已有卡片预填（J1–J4）。
- **引擎能力补齐（N1–N14）**：
  - **N1**：文件补丁新增目录级操作 `delete_dir`、`copy_dir`、`move`（含跨分区移动），走递归快照与 `safepath` 校验并支持逐字节回滚。
  - **N2**：接入外部 `secilc` 探测与 `.cil` 策略编译验证，工具缺失时明说未验证、绝不假报通过。
  - **N3**：修复 `ApplySELinuxPolicyPatch` 失败回滚 `RevertPending` 的 `allowedRoots` 传参，并收口旧版写入无效 `.te` 的 `inlineRules` 入口。
  - **N4**：`CardOutputAVB` 显式列出所有未同步的 `hash`/`hashtree`/`chain` 描述符、`flags != keep` 跳过哈希同步与解析失败提示，不再静默跳过。
  - **N5**：修正 `payload.bin` 仅含 `partial_update=true` 时的增量误报（降为附带信息）；断点检查点持久化 `allowIncremental`；支持提供基线镜像目录（`BaseImagesDir`）时执行 `SOURCE_COPY` 差分合并与 SHA-256 校验。
  - **N6**：`vendor_boot` 回打包对比原分区体积，超限时显式返回 `overflowBytes` 与超出字节数警告。
  - **N7**：打通 ELF 缺失 `.so` 依赖报告到一键生成供体补齐卡片（含传递依赖解析与供体缺失项明列）。
  - **N8**：`magiskboot` 引擎不支持的选项（`PadToOriginal`、`RamdiskFormat` 覆盖、`BootconfigOverride`）改为显式写入 `Warnings`，不再静默忽略。
  - **N9**：共享配方导入 Diff 预览强制展示其中自定义脚本卡片的完整命令内容，含已启用脚本卡时需勾选确认后才允许导入。
  - **N10**：修正导入供体/底包卡片描述，与实际「校验/绑定已解包工程」行为保持一致。
  - **N11**：`text_replace` 未命中、`delete_file`/`delete_dir`/`copy_from_donor`/`copy_dir`/`move` 目标不存在时不再计入改动文件，改为逐条在摘要与 `missedRules` 明说。
  - **N12**：`CardOutputSuper` 检测看板外手动修改且早于原镜像的分区工作树，未自动回打包时明说仍使用旧镜像。
  - **N13**：Prop 合并卡支持预设规则注入（指定键 + 自定义值，同步改遍工作树所有 `.prop` 中的同名定义，必填值留空直接报错不写空值）。
  - **N14**：线刷包导出卡支持导出阶段同名镜像替换（如 I3 免熔断五镜像）与 `onlyPartitions`/`wipeData`，缺任一镜像明确报错不报整体成功。

## [2.0.19] - 2027-01-01

### Added
- **外部移植工具链接入（`magiskboot` / `aapt2` / `zipalign` / `apksigner`）**：
  - 在设置页与 `toolset` 增加外部工具路径配置与自动探测（手动路径 → `tools_runtime\external\` → `PATH` → Android SDK `build-tools`），缺失时明确提示缺失项与放置位置，绝不静默回退或假成功。
  - 在现有 Boot / `vendor_boot` 工作台复用入口接入 `magiskboot` 引擎（支持解包、`ramdisk/` 同步编辑、重打包与二次解包校验）。
  - 在改包注入区新增 APK 资源编译、对齐与重签卡片（`aapt2 compile/link` + `zipalign` + `apksigner sign/verify`），严格使用用户自备 keystore 并通过环境变量传密，工具不内置也不生成冒充原厂签名。
- **SELinux `avc: denied` 日志 → 补规则流程**：
  - 支持导入 logcat/dmesg 日志文件、粘贴文本或读取当前 ADB 设备日志，去重聚合生成 `.cil` / `.te` 候选规则，并将**相机 HAL**与**性能 / 功耗 HAL**独立分组显示。
  - 所有候选规则默认不勾选，显式标注免责与安全提示，写入前展示统一 Diff 预览，写入 `plat_sepolicy.cil` 等路径时自动创建快照支持一键回滚。
- **`payload.bin` 增量/差分包识别与非阻断提示**：
  - 解码 `manifest.partial_update` 并综合检查 `minor_version`、`old_partition_info` 与差分操作类型，导入时展示明确的 manifest 判断依据与建议换全量包提示；全量包不弹提示，增量包允许用户确认后继续原有流程。

### Fixed
- **移植看板端到端链路断点修复与自检报告**：
  - `CardOutputSuper` 自动回打包前置修改卡改动过的 ext4 / EROFS 分区工作树后再交由 `lpmake` 重组 `super.img`。
  - `CardOutputAVB` 在保留 flags 模式下自动匹配 `vbmeta.img` 中的 `HashDescriptor`，调用 `avb.SignWithPartitionHash` 更新分区哈希后重签；`CardOutputExportFastboot` 在已产出 `super.img` 时不再重复导出已并入 `super` 的逻辑分区镜像。
  - 新增端到端回归测试与自检记录 `docs/porting-e2e-selfcheck-report.md`（已明确标注未真机验证及需外部手工完成的步骤）。

## [2.0.18] - 2026-12-31

### Fixed

- 移植卡片中止时，恢复同一运行中较早卡片已修改的文件，避免留下部分应用的更改。
- 等待锁后重新检查脚本同意状态，并在运行更新卡片时保留并发编辑。
- 统一 junction 写入器锁，并保护主板保存、删除与撤销操作免受并发更改影响。

## [2.0.17] - 2026-12-31

### Fixed

- 移植快照与回滚时拒绝符号链接及 Windows 重解析点等链接路径，避免越界访问。
- 配方重命名与删除操作增加明确确认，避免误操作。
- 修复主板专属写入器的选择优先级，优先使用与目标主板匹配的写入器。
- 修复应用日志保留逻辑，确保日志按预期保留与清理。

## [2.0.16] - 2026-12-31

### Fixed

- 修复测试夹具在 CI 中因工作目录不可写导致的失败（改用系统临时目录）。
- GitHub Actions Release 工作流在 Release 已存在时改为上传并覆盖构建产物，确保云端构建的 ZIP 与 SHA256SUMS 附加到 Release。

## [2.0.15] - 2026-12-30

### Fixed
- **Issue #13（应用层死锁、托盘回调泄漏、依赖补丁与 super 双目录）**：
  - 修复 `CardOutputAVB` 在持有 `projectLocks` 期间调用 `ListAVBKeys()` 引发的 `projectLocks` / `avbKeyMu` AB-BA 死锁（改为加锁前预解析默认密钥）。
  - 修复 `scheme_runner` 在 `debloat`/`run_command` 步骤无 `artifacts` 时未刷新 `"dir:"` 摘要及断点恢复降级未清理旧 `workTree` 的问题。
  - 修复 `smart_unpack` 对已创建的 `super.img` 工作目录重复调用 `ReserveUniqueDir` 导致遗留未登记 `-2` 副本目录的问题。
  - 修复 Windows 单实例唤醒 `FindWindowByTitle` 每次调用 `syscall.NewCallback` 耗尽回调表导致崩溃的问题（改为 `sync.Once` 单回调 + 令牌映射）。
  - 修正 `patches/go-diskfs-v1.9.6-inode128.patch` 的 `b[0x9c:0xa0]` 切片边界及 `patches/go-erofs-v0.3.2-spool-cleanup.patch` 提早返回时的 `cleanupSpool()` 清理遗漏。
- **Issue #14（核心安全边界、解压/稀疏炸弹、循环目录与外部 xz 管线死锁）**：
  - `payload` 外部 `xz.exe` 解码改为错误时立刻取消上下文并设置 `WaitDelay`，防止输出写满/解压炸弹触发管道死锁。
  - `samsung/odin` 回打包强制校验成员名与 `safepath.EnsureSafeTarget`，拒绝 Windows 保留设备名及尾部点/空格；`odin-manifest.json` 改走 `safepath.WriteFileInRoot`。
  - `sdat` 增加 128 GiB 输出/累计写入上限与落盘前磁盘空间校验；`f2fs` 对齐底层镜像块数上限、拒绝尾部点/空格与 Windows 大小写碰撞。
  - `imgengine` EROFS 安全宿主探测与解包增加 `ctx`、最大深度（64）与 inode 环路防护；`romdiff` ZIP 盘点增加单成员（64 MiB）与累计（16 GiB）流式解压上限；`porting/ops` 与 `forceadb` 全面接入 `safepath` 路径校验与符号链接跳过。
- **Issue #15（后端健壮性、锁覆盖、快照、`safepath` TOCTOU 与插件/解包边界）**：
  - `ArchiveWorkspaceWorkTrees` 同时扫描 `03-已解包分区` 与旧目录名并跳过符号链接；`RemoveAVBKey` 阻止在运行 AVB/方案/移植任务时删钥；`DeletePortingBoard` 阻止删除正在执行的看板。
  - 为 `AutoFixCrossFSFstab`、`CleanWorkTreeDebugFlags`、`ApplyForceADB`、`RepackBootImage` 及 6 个后台工作器补齐/升级为可取消 `lockProjectContext`；`CardModifyFstab` 与 `CardModifyForceADB` 补齐写入前路径校验与完整快照记录。
  - `safepath.OpenWriteFileInRoot` 在 `Truncate(0)` 前基于已打开句柄校验 `GetFinalPathNameByHandle` 仍位于真实根内，封堵 TOCTOU；`pluginhost` 终止后 `drainDone` 增加 2s 有界超时；`sparse` 增加 128 GiB 逻辑上限；`oppo/super_map` 改用临时文件原子重命名；`bootimg`、`huawei`、`oppo`、`semantic`、`updater` 与插件补齐边界与写错检查。
- **Issue #16（前端状态同步、重复打开路径处理器、启动水合覆盖、退出刷盘与删除竞态）**：
  - 统一收敛 `[data-open-path]` 处理器至 `main.ts`（设置页目录显式标记 `data-open-path-create="1"`，文件结果打开父目录），消除点击一次触发双弹窗问题。
  - `hydrateSecondaryState` 改为通过 `portingSync.beginListFetch` / `applyListResponse` 合入看板列表，避免启动竞态覆盖本地脏改动。
  - 新增 `flushBeforeExit()`，在关闭退出、设置页退出与更新应用前统一等待脏看板刷盘与方案草稿确认；修复 `portingSync` 在途保存结束时对已删看板重新标脏或报错的问题，并将整板回滚接入 `busyOps` 与同步状态重置。
- **Issue #17（前端竞态、`busyOps` 防重入、IME 组合过滤、输入失焦吞点击与 PropEditor 草稿保护）**：
  - 为工作台、分区工具、方案管线、移植看板与日志导出等高频提交操作补齐 `busyOps` 防重入与在途状态同步。
  - 修复搜索/筛选输入框在中文 IME 组合输入期间触发重绘打断选词及编辑框 `blur` 重绘吞掉按钮点击的问题。
  - `PropEditor` 切换行/切换文件/切工作树/重新加载时检测未保存草稿并弹窗确认，避免误丢编辑内容；新增 `v2015-issue16-regression.test.cjs` 与 `v2015-issue17-regression.test.cjs` 回归测试。

## [2.0.14] - 2026-12-29

### Fixed
- **v2.0.9 下一轮修复任务单第五批（5.1–5.2：缓存诚实性与未落盘需求收口）**：
  - **5.1 线刷包预览缓存升级为全文件流式 SHA-256 指纹**：`internal/core/fastboot/archive.go` 的 `computeArchiveFingerprint` 移除 >64 MiB 32 点抽样，统一对任意大小归档做可取消（1 MiB 分块响应 `ctx.Err()`）的全文件流式 SHA-256 校验，彻底消除抽样间隙盲区；冷 `Inspect`（无同路径/大小/mtime 缓存候选时）跳过前置哈希避免重复读盘，命中候选时通过全文件 SHA-256 精确判定命中或失效。
  - **5.2 刷机教程文档未内嵌说明**：按用户在本会话早先明确指示（“教程中心就算了，功能全部加上”），未将 `OmniForge-刷机教程提炼.md` 内嵌为界面教程中心；仅落地其中提取的实用工具能力，并在验收报告中明确说明而非静默搁置。

## [2.0.13] - 2026-12-29

### Fixed
- **v2.0.9 下一轮修复任务单第四批（4.1–4.3：前端状态与竞态收口）**：
  - **4.1 已删看板墓碑防复活**：`frontend/src/portingSync.ts` 新增 `deletedBoardTombstones`、`markDeleted` 与 `isDeleted`，在 `applyListResponse`、`applyPushUpdate` 与 `mergeImportedSingleCard` 中统一过滤已删除看板 ID；`frontend/src/main.ts` 的 `deleteActivePortingBoard` 删除成功后写入墓碑，防止在途慢列表响应或延迟 `porting:updated` 推送导致已删看板复活。
  - **4.2 离开移植区所有入口统一先落盘**：`frontend/src/main.ts` 的 `switchZone` 与 `jumpToFeatureById` 改为 `async Promise<boolean>`，离开 `porting` 且当前看板有未保存改动时先 `await ensureActivePortingBoardSaved` 并在保存失败时阻断切区；移除侧边栏 `data-sidebar-project-tab` 直接写 `this.activeZone = 'projects'` 的旁路；`frontend/src/ide/idePanels.ts` 的右栏快捷跳转（`data-ide-jump-tool`）、左树节点点击与右键菜单全部等待 `switchZone` 回执后再修改 `projectTab`/`activeToolByTab`。
  - **4.3 删除看板与远程 Payload 提取接入 `busyOps`**：`deleteActivePortingBoard`（`porting:delete-board`）、`payload-remote-extract` / `payload-remote-extract-unpack`（`payload:remote-extract`）与 `payload-remote-probe`（`payload:remote-probe`）统一接入应用级 `app.busyOps.run`，并在 `porting.ts` / `projectsWorkbench.ts` 渲染层同步按钮 `disabled` 与提交中文案，防止 `render()` 重绘后重复提交。

## [2.0.12] - 2026-12-29

### Fixed
- **v2.0.9 下一轮修复任务单第三批（3.1–3.6：安全边界与资源上限）**：
  - **3.1 `safepath` 根本身联接点与预存硬链接防护**：`internal/core/safepath/safepath.go` + `safepath_windows.go` + `safepath_other.go` 新增 `checkRootNotReparse`（拒绝根目录本身为符号链接/NTFS 联接点）与 Windows `GetFinalPathNameByHandle` 真实路径解析；`OpenWriteFileInRoot` 在打开前及已打开句柄上（截断前）校验 `NumberOfLinks > 1` / 重解析点，防止经预存硬链接覆写根外文件。
  - **3.2 `payload` 零声明体积大偏移稀疏炸弹防护**：`internal/core/payload/payload.go` 与 `remote.go` 的 `estimateSelectedPayloadBytes`、`validateExtentBounds`、`payloadWriteBudget.accountSpan`、`zeroExtents` 与 `extentWriter.Write` 在 `WriteAt` 落盘前将 `(StartBlock + NumBlocks) * blockSize` 计入单分区与跨分区累计逻辑体积预算，即使 `NewPartitionInfo.Size == 0` 也拦截大偏移稀疏放大。
  - **3.3 GIF 多帧总像素累积上限**：`internal/core/semantic/bootanim_builder.go` 的 `validateGIFBeforeDecode` 累加所有 `0x2C` 帧描述符像素并受 `maxGIFTotalPixels`（256,000,000 像素）约束，在 `gif.DecodeAll` 分配缓冲前拦截多帧像素炸弹。
  - **3.4 `romdiff` 补丁导出 tar/zip 流式体积上限**：`internal/core/romdiff/export_patch.go` 的 `streamArchiveFilesToZip` 新增 `copyBoundedPatchMember`，对 tar.gz 与 zip 分支同时执行单成员（64 GiB）与累计（128 GiB）流式字节上限，超限中止并自动清理半成品 ZIP。
  - **3.5 远程 Payload 探测请求与响应体超时**：`internal/core/payload/remote.go` 的 `newHTTPRangeReaderAt` 使用 `context.WithTimeout` 约束探测请求，并以 `readFullWithIdleTimeout` 替代裸 `io.Copy` 读取 1 字节探测体，防止服务器回完 206 响应头后卡死响应体。
  - **3.6 `sdat` `brotliStreamReader.Close()` 有界超时**：`internal/core/sdat/sdat.go` 为 `Close()` 阶段的尾部排空与 `cmd.Wait()` 引入 `brotliCloseTimeout`（默认 5s），超时后强制终止子进程并返回超时错误，正常快速退出不受影响。

## [2.0.11] - 2026-12-29

### Fixed
- **v2.0.9 下一轮修复任务单第二批（2.1–2.5：事务、回滚与不丢数据）**：
  - **2.1 快照遍历遇不可读子目录中止**：`internal/core/porting/snapshot.go` 的 `RecordBeforeWrite` 在 `filepath.WalkDir` 回调遇到 `wErr != nil` 时不再静默 `return nil`，改为返回 `OF-1009`（`CodeStateSaveFailed`）错误并中止破坏性写入。
  - **2.2 回滚失败不再吞错并如实回报备份位**：`internal/core/sdat/sdat.go`（`restoreOldDat`）、`internal/core/imgengine/erofs_staging.go`（`restoreWorkDirBackup`）、`internal/core/updater/state.go`（`saveUpdateState`）与 `internal/app/project_relocate.go` 检查回滚/落盘重命名错误；回滚失败时返回真实错误与备份路径，不再声称原文件完好/已恢复（全仓非测试代码 `_ = os.Rename` 清零）。
  - **2.3 CPIO 同 `Ino` 异内容不再硬链静默覆盖**：`internal/core/bootimg/vendor_boot.go`（`extractCPIOEntriesToDir`）与 `cpio.go`（`ParseNewcCPIO`）仅在 `Ino != 0 && Nlink > 1` 且数据长度与 SHA-256 一致时使用 `os.Link` 去重，同 `Ino` 不同内容按独立文件写出。
  - **2.4 看板保存对已删/缺失目标不再返回成功**：`frontend/src/portingSync.ts`（`saveBoard` / `executeSingleSave`）与 `frontend/src/main.ts`（`saveActivePortingBoard`）对空/不存在/排队期间被删除的看板返回 `false` 并调用 `onSaveError`，不再返回假阳性 `true`。
  - **2.5 非活动脏板独立自动保存定时器与关窗刷盘**：`frontend/src/main.ts` 与 `portingSync.ts` 将单全局 `portingAutoSaveTimer` 改为按 `boardId` 隔离的 `portingAutoSaveTimers` Map，保存活动板不会取消非活动脏板定时器；`onCloseRequested` 触发 `saveAllDirtyBoards` 刷盘并在失败时显式报错。

## [2.0.10] - 2026-12-29

### Fixed
- **v2.0.9 下一轮修复任务单第一批（1.1–1.3：死锁与并发收口）**：
  - **1.1 快照回滚与运行中卡片并发写同一工作树**：`RollbackPortingSnapshot` 与 `RollbackPortingSingleFile` 新增 `portingActiveBoards` 活动看板检查（运行中直接拒绝返回 `OF-1006`），并通过新增的排序去重多根锁 `lockProjectContexts` 对全部 `allowedRoots` 加与卡片执行相同的项目锁。
  - **1.2 输出类卡片项目锁与原子唯一路径预留**：`derivePortingCardWriteLockTarget` 为 Root/Super/AVB/Export 7 类输出卡片补齐项目锁目标；删除非原子 `sysinfo.ResolveUniqueOutputPath`，以内核原子的 `sysinfo.ReserveUniqueDir`（`os.Mkdir`）与 `sysinfo.ReserveUniqueFile`（`O_CREATE|O_EXCL`）替换全仓 16 处调用点。
  - **1.3 取消窄窗口持久化**：`taskqueue.Queue` 增加 `inFlightSubmits` + `pendingCancels`，覆盖 `OnBeforeEnqueue` 到入表之间的取消窗口并在入表时直接置为 `StatusCancelled` 不再调度执行；`CancelPortingRun` 同步持久化 `portingCancelPending`。

## [2.0.9] - 2026-12-29

### Fixed
- **v2.0.4 修复任务单第五批（5.1–5.5：低优先级残留全量清零）**：
  - **5.1 线刷包预览缓存指纹覆盖中间内容（条目52）**：`fastboot/archive.go` 升级为 `computeArchiveFingerprint`——≤ 64 MiB 归档执行全文件流式 SHA-256；> 64 MiB 超大线刷包采用 32 点等距分层采样（首、尾及 30 个内部区间各 4 KiB，共 128 KiB I/O），同 size+mtime 改动文件中间字节即时失效缓存。
  - **5.2 `fsctx` 检查 `scanner.Err` 与上下文读入上限（条目53 残留）**：新增 `ParseFsConfigStrict` / `ParseFileContextsStrict`（检查 `scanner.Err()` 拒绝超长行截断）与 `readBoundedFile`（单文件 64 MiB 上限），`fsctx.Load` 与 `imgengine` EROFS 上下文解析同步接入。
  - **5.3 更新包 ZIP Windows 尾随空格/点别名拦截（条目51 残留）**：`extractUpdateZipSafely` 按 Windows NTFS 规则规范化查重键（逐段去尾随空格/点并忽略大小写）且显式拒绝尾随空格/点条目。
  - **5.4 `erofslab` 真实路径防联接点/大小写别名递归包含（条目58 残留）**：新增 `isPathInsideDirResolved` 与 Windows `GetFinalPathNameByHandle` 真实路径解析，彻底拦截经由 NTFS Junction 或大小写别名指向工作树内部的输出路径。
  - **5.5 已修条目 6 项小残留全清**：
    - **#12 `internal/app/updater.go`**：原地更新脚本启动并触发退出后若进程仍存活，延时复位 `updateApplying` 与 `forceQuit` 允许用户重试。
    - **#21 `internal/core/sysmodule/sysmodule.go`**：非空非法分区名直接返回 `OF-1002` 错误（`MapModuleDestPath` 返回空串），不再静默降级到 `system/`。
    - **#34 `internal/core/f2fs/f2fs.go`**：符号链接提取失败不再静默吞掉，记录 `SymlinksFailed` / `SymlinkFailures` 并在进度摘要中明确报告（`ctx` 取消则直接返回错误）。
    - **#40 `internal/core/superimage/image.go`**：按 AOSP `liblp`/`libsnapshot` 规范放行 `LP_PARTITION_ATTR_DISABLED`（停用/回收快照分区）与活动分区的物理扇区复用，同时继续严格拦截活动分区间的非法物理区段重叠。
    - **#54 `internal/core/applog/applog.go`**：`Close()` 后调用 `Log` / `LogWithMeta` 直接丢弃，不再追加环形缓冲也不触发 panic。
    - **#55 `internal/core/executil/executil.go`**：核查全部 12 处 `runner.Run` 调用方均无需 >16 MiB 输出，并在 `Result` 暴露 `StdoutTruncated` / `StderrTruncated` 截断标记。

## [2.0.8] - 2026-12-29

### Fixed
- **v2.0.4 修复任务单第四批（4.1–4.7：前端状态与保存链机制彻底改造）**：
  - **4.1 真正串行的看板保存队列与回执（新5）**：新增 [portingSync.ts](frontend/src/portingSync.ts) 的 `PortingSaveCoordinator`，全局单飞 `drainLoop` 保证同一时刻最多只有 1 个 `savePortingBoard` 请求在飞，后续并发保存合并并按最新快照顺序提交；`saveActivePortingBoard` 返回 `Promise<boolean>` 真实回执，保存失败保留 `dirty` 并报错提示。
  - **4.2 离开当前看板统一校验保存回执（条目2 残留）**：切板（标签/下拉）、新建、克隆、功能跳转（`dyn:card:*`）、删板、配方导入/执行全部接入 `ensureActivePortingBoardSaved` + `selectPortingBoard`；保存失败阻断离开并保留编辑；`waitUntilClean` 保证 `await` 期间继续产生的编辑自动排队落盘后再放行。
  - **4.3 按看板追踪脏态与列表响应版本保护（条目3 残留）**：`dirtyBoardIds` / `mutationSeqByBoard` / `lastSavedVersionByBoard` 改为按看板维度独立追踪，`ensurePortingLoaded` 通过 `beginListFetch` + `applyListResponse` 保护全部活动与非活动脏板及新近保存的看板，杜绝慢响应整表回退。
  - **4.4 推送合并推进序号与单卡增量合并（条目4 残留）**：`onPortingUpdated` 在本地脏态或保存飞行中时仅合并运行态字段并推进该板序号、排队串行回写；配方导入预保存失败中止导入；`importPortingSingleCard` 改为 `mergeImportedSingleCard` 仅合并新增卡片，不再整板覆盖其他卡片本地编辑。
  - **4.5 全局 `ExclusiveOpGuard` 替代闭包 `busy` 标志（新6 / 条目6 残留）**：将 `recipeConfirmBusy`、`compareToPortingBusy`、看板新建/克隆防重全部迁移至 `app.busyOps`（跨 `render()` 持久有效），防止飞行中重绘后重复触发；`compare-to-porting` 校验保存回执，保存失败显式报错而非误报“已注入”。
  - **4.6 异步上下文校验与草稿保护（条目46 残留）**：配方预览绑定 `portingImportPreviewRawText` + `portingImportPreviewSeq`，修改输入文本即失效旧预览并禁止错配确认；`scan-fstab` / `scan-vintf` 与异步文件选择器均捕获 `(boardId, cardId)` 并在完成时核验一致后落地；方案编辑器 `isSchemeDraftDirty` 纳入步骤参数草稿并在新建/切换/导入/克隆前弹窗确认；切换 ADB `serial` 或设备变更时清空旧 `devForceADBDiag` 体检结果。
  - **4.7 新建看板防重与远程 Payload URL 变更清理旧分区 UI（新问题低项）**：新建看板纳入 `app.busyOps`（`porting:create-board`）；远程 Payload 改 URL 时即时移除 `[data-role="payload-remote-result"]` DOM 并禁用提取按钮，避免残留旧分区列表误导。

## [2.0.7] - 2026-12-29

### Fixed
- **v2.0.4 修复任务单第三批（3.1–3.13：可绕过的检查 / 上限 / 路径防护）**：
  - **3.1 `payload` 远程无上限与本地求和回绕（条目14 / 新9）**：提取预估统一使用溢出安全的 `addUint64Checked` / `mulUint64Checked` 拦截 `uint64` 回绕；本地与远程提取共享流式累计写入配额 `payloadWriteBudget`（128 GiB），在 `extentWriter.Write` 与 `zeroExtents` 写入过程中实时拦截并自动清理残缺文件。
  - **3.2 `manifest` 条目与 extents 上限解析期拦截（条目18 / 新12）**：`UnmarshalManifest` 新增流式解码配额 `manifestDecodeBudget`（分区 ≤ 256、操作 ≤ 500,000、src+dst extents ≤ 2,000,000），解析期超限立即中止，阻止内存放大。
  - **3.3 Odin LZ4 流式单成员与全包累计上限（条目43 / 新10）**：`odinLimitWriter` 在 LZ4 流式解压和 tar 拷贝过程中实时拦截单成员 64 GiB 与全包 128 GiB 上限，超限立即中止并删除半成品。
  - **3.4 统一父目录符号链接/联接点防护（新14 / 条目16、57 残留）**：新增公共安全路径包 `internal/core/safepath`（逐级 `Lstat` + Windows `FILE_ATTRIBUTE_REPARSE_POINT` 联接点检测 + `EvalSymlinks` 双重校验），全量覆盖 OPPO（QC/MTK/OPS/OZIP）、Odin、`bootimg`（含 `vendor_boot`、分段文件与大小写不敏感重复条目拦截）、EROFS safehost、ext4、F2FS、华为 `UPDATE.APP`。
  - **3.5 OPPO 重叠检查 O(n log n) 与条目上限（条目16 / 新15）**：XML 解析期强制条目上限（50,000）并周期检查 `ctx.Err()`；QC/MTK/OPS 统一改用 `validateEntrySpans` 排序后相邻比对（O(n log n)）取代 O(n²) 双重循环。
  - **3.6 `cpio` 硬链接落盘去重（条目17 残留）**：`bootimg` 与 `vendor_boot` 解包同一 `Ino` 常规条目复用首个文件并通过 `os.Link` 创建硬链接，失败回退复制并计入总磁盘写入上限。
  - **3.7 PAX sparse 拦截与全量 tar 计数（条目38 / 新13）**：`fastboot`（覆盖 `Inspect`/`ExtractSelection`/`Repack`/`ExportScriptPackage`）、`samsung/odin`、`romdiff` 全部 6 处 `tar.NewReader` 入口统一拦截 GNU 与 PAX (`GNU.sparse.*`) sparse 头并强制 100,000 条目上限。
  - **3.8 `ext4` 提取累计体积与目录深度上限（条目39 / 新17）**：`unpackExt4` 与 EROFS 对齐，增加 64 层目录深度与 128 GiB 流式累计写入上限，超限中止并删半成品。
  - **3.9 GIF 帧级尺寸与总帧数解码前校验（条目19 / 新16）**：新增 `validateGIFBeforeDecode` 零像素分配预扫全部 `0x2C` 图像描述符与扩展子块，拒绝单帧超 4096×4096 / 1200 万像素或总帧数超 600 的畸形 GIF。
  - **3.10 远程 Range 强制校验 `Content-Range` 与读空闲超时（条目41 残留）**：缺失、区间不符或总长不符的 `Content-Range` 均拒绝；新增 `readFullWithIdleTimeout` 拦截慢速滴流与卡死连接。
  - **3.11 `sdat` brotli `stderr` 与 `Close` 排空上限（条目45 残留）**：`sdatCappedBuffer` 限制 `stderr` 为 16 KiB；`brotliStreamReader.Close` 限制尾流排空 64 KiB，超出立即终止子进程。
  - **3.12 OPPO 清单密钥权限与内置密钥去落盘（条目59 残留）**：OZIP 永不落盘 `AESKeyHex`；QC/MTK 使用内置配置时省略明文密钥并在回打包时按配置名解析；全部 OPPO 清单统一按 `0600` 写入并补充 Windows NTFS ACL 说明。
  - **3.13 `go-diskfs` inode128 补丁下限与写路径加固**：`inodeFromBytes` 严格校验 `sb.inodeSize >= 128` 且 `<= sb.blockSize`，`toBytes` 兼容 128B inode 防止越界 panic；重生成并校验 [go-diskfs-v1.9.6-inode128.patch](patches/go-diskfs-v1.9.6-inode128.patch)，实测真实 128B inode ext4 镜像解包 → 编辑 → 回打包 → 回读往返通过。

## [2.0.6] - 2026-12-29

### Fixed
- **v2.0.4 修复任务单第二批（2.1–2.11：防数据丢失 / 删错文件 / 假成功）**：
  - **2.1 快照恢复目标路径越界与半回滚防护（条目20 / 新8）**：`SnapshotStore.Restore` / `RestoreSingleFile` 强制由调用方传入看板工作树根目录白名单 `allowedRoots`；拒绝 `boardID`/`snapID` 目录穿越；全量预检所有条目的目标路径（含父目录符号链接解析）与备份文件后才落盘；执行期先暂存撤销备份，任一步失败自动回滚已恢复文件并明确报告结果。
  - **2.2 导出脚本全量转义防注入（条目22 / 新7）**：`ExportFastbootFolderWithOptions` 生成的全部 6 份脚本（`flash_all` / `flash_inactive_slot` / `rollback_original` `.bat` & `.sh`）统一对分区名与镜像文件名做完整引用与转义（sh 单引号转义、bat 移除 `EnableDelayedExpansion` 并双写 `%` + 引号包裹）。
  - **2.3 `persistBoard` 保存失败显式中止与报错（条目27 残留）**：`submitPortingExecution` 全部 8 处 `persistBoard` 调用点均处理返回值，初始/中间/最终保存失败立即中止并报失败，附加 `defer` 兜底避免磁盘残留 `Running=true`。
  - **2.4 精简删除卡快照记录失败中止删除（条目23 残留）**：`CardModifyDebloat` 删本体模式不再用 `_ =` 吞掉 `RecordBeforeWrite` 错误，`SnapshotStore.Restore` 不再吞 `Commit` 错误。
  - **2.5 新建运行中断点受保护且删除原子化（条目28 残留）**：新建 `scheme_run` 与 `payload_extract` 检查点时立即登记 `activeCheckpoints` 并在结束时释放；`DeleteTaskCheckpoint` 在同一把 `cpMu` 锁内原子完成检查与删除。
  - **2.6 断点续做目录产物清单完整性校验（条目32）**：新增 `dirInventoryDigest` 记录目录全部文件清单、体积与首尾哈希摘要（`dir:<sha256>`）写入检查点，续做时不再因目录仅非空而误跳过残缺工作树。
  - **2.7 `payload` 操作输出过短与分块溢出校验（条目35 / 新11）**：`extentWriter` 累计追踪已写与溢出字节并在 op 结束后调用 `validateExactLength`（本地与远程提取路径同步接入），过短或分块小写溢出立即中止且清理残缺镜像。
  - **2.8 `sdat` 双文件事务落盘与 64 MiB 边界修正（条目37 残留）**：`ConvertImgToSdat` 覆盖既有 `.new.dat` 前先暂存旧文件，第二步重命名 `transfer.list` 失败时自动回滚恢复旧 `.new.dat` 保持配对完好；`parseTransferListReader` 精确支持恰好 64 MiB 上限。
  - **2.9 结构 `payload.bin` 拒绝覆盖输入与防并发临时文件碰撞（条目44 残留）**：`BuildStructuralPayload` 拒绝输出路径与输入相同，改用 `os.CreateTemp` 与 `O_CREATE|O_EXCL` 原子分配唯一输出路径，并发构建同目录互不干扰。
  - **2.10 移除非原子 `allocateUniquePath`（条目26 残留）**：`scheme_runner.go` 全部 4 处剩余调用点（`fastboot_script`、`fastboot_tgz`、`sign_avb` footer/vbmeta）统一改用 `allocateUniqueDir` 与 `reserveUniqueFilePath`（`O_CREATE|O_EXCL`），并删除旧 `allocateUniquePath`。
  - **2.11 EROFS 暂存防固定名劫持与跨卷安全迁移（新18）**：新增 [erofs_staging.go](internal/core/imgengine/erofs_staging.go)，改用同盘随机暂存目录（不再使用固定 `C:\of-etmp`）并校验非符号链接/联接点；迁移前先将原 `workDir` 备份移位，跨卷 `Rename` 失败自动回退安全递归复制，复制失败自动恢复原 `workDir`。

## [2.0.5] - 2026-12-29

### Fixed
- **v2.0.4 修复任务单第一批（1.1–1.9：死锁 / 永久卡死 / 并发互斥修复）**：
  - **1.1 锁顺序反转死锁与历史文件保护（条目48 / 新1）**：为无线 ADB 历史与最近文件新增独立锁 `wirelessADBMu`、`recentFilesMu`，严格遵守全局锁序 `workspaceMu -> {hashMu, wirelessADBMu, recentFilesMu, ...}`；JSON 损坏时返回 `OF-xxxx` 错误并保留原文件不再覆盖。
  - **1.2 排队中取消泄漏占用标志（新2 / 条目10 残留）**：`taskqueue.Queue` 新增 `SubmitWithHooks`（`OnBeforeEnqueue` + 保证至少/至多触发一次的 `OnDone`），排队中取消与 `Shutdown` 均触发终态清理；移植看板、批量方案、纯瘦身重打三处统一接入。
  - **1.3 批量方案 × 瘦身回打包交叉死锁与连续项目锁（条目8 / 新3 / 条目24）**：`RunSchemeBatchFolders` 改为内联执行每份固件方案管线，`RunWorkTreeSlimAndRepack` 改为持续持有项目锁并内联执行 EROFS/ext4 回打包，彻底移除 `waitForTaskTerminal` 与 2-worker 队列自等死锁。
  - **1.4 看板登记防“复活”与提交窗口取消（新4 / 条目9、10 残留）**：在 `portingRunMu` 下先预占、借 `OnBeforeEnqueue` 在入队可见前完成 `(boardID <-> taskID)` 映射、`OnDone` 校验 taskID 后释放，并增加 `portingCancelPending` 兜住提交瞬间取消。
  - **1.5 看板写工作树卡片锁全覆盖（条目9 残留）**：新增 `derivePortingCardWriteLockTarget` 覆盖全部 10 类写工作树卡片（含 `targetRoot` / `rootDir` / `workTree` / `workDir` / `baseRoot` / `donorRoot`）。
  - **1.6 清理独占补齐全部提交入口（条目11 残留）**：`submitPortingExecution` 持 `workspaceMu.RLock` 至入队完成，`unpackFastbootArchiveDirect` 补齐 `workspaceMu.RLock`。
  - **1.7 & 1.8 `projectLocks` 引用计数与别名/取消修复（条目49 / 新19 / 条目29 / 新20）**：改为引用计数 + `chan struct{}` 信号量，无人持有且无人等待时才删除，彻底消除 256 淘汰竞态与取消等待 goroutine 泄漏；锁键经 `projectLockKey`（`Abs + 逐级 EvalSymlinks + pathIdentity`）统一归并相对/绝对/符号链接别名。
  - **1.9 设备日志停抓取句柄与代次隔离（条目47）**：回调先校验 `sessionID` 再落盘与入内存，`stopLocked()` 停止后强制刷盘并关闭原始日志文件句柄，CLI/TCP 取消时立即关闭底层流，杜绝旧抓取串话与句柄泄漏。

## [2.0.4] - 2026-12-28

### Fixed
- **完成 v2.0.1 60 项审计任务单剩余全部收尾项**：
  - `scheme_runner.go`（#26）：`export` 步骤透传 `ctx` 支持大包导出实时取消；采用 `O_CREATE|O_EXCL` 与原子 `Mkdir` 消除并发导出 `allocateUniquePath` TOCTOU 同名互覆。
  - `f2fs.go`（#34）：补齐 `writeInodeDataTo` `ctx` 取消检查、单文件 16 GiB / 累计 64 GiB 上限、截断显式报错，以及同 inode 硬链接 `os.Link` 去重提取。
  - `sdat.go`（#37）：`transfer.list` 增加 64 MiB / 50 万行上限防 OOM；`ImgToSdat` 拦截输出覆盖源输入镜像，并先完成 `.new.dat` 与 `.transfer.list` 双临时文件落盘后再原子提交。
  - `imgengine.go`（#39）：ext4 解包遇到 `Nlink > 1` 硬链接文件时通过 `os.Link` 复用首个宿主机文件，避免重复流式复制放大磁盘占用。
  - `payload/xz.go`（#42）：纯 Go LZMA Range Decoder 在输入字节耗尽时标记 `truncated` 并显式报错，不再以零字节静默继续解码。
  - `device_log.go` / `devicelog/adb.go`（#47）：CLI `adb logcat` 取消时通过 `context.AfterFunc` 立即关闭管道并终止子进程，并将停止等待超时提高至 6 秒，消除 goroutine/句柄残留。
  - `fastboot/archive.go`（#52）：预览缓存键增加首尾 4 KiB 内容 SHA-256 指纹，避免同大小同 mtime 修改文件命中旧预览。
  - `portingPanels.ts` / `main.ts` / `schemes.ts`（#46）：移植面板所有异步选择/探测/分析操作在发起时锁定 `targetBoardId` 与 `targetCardId` 防止结果落错看板或卡片；方案编辑器在刷新/激活/删除其他方案时自动保留未保存草稿。

## [2.0.3] - 2026-12-28

### Fixed
- **真实固件（Xiaomi 15 · HyperOS OS3.0.307.0 / Android 16）实测缺陷修复**：
  - **支持 128 字节 inode ext4 镜像解包（`persist.img`）**：更新 vendored `go-diskfs` `inodeFromBytes` 并新增补丁 [go-diskfs-v1.9.6-inode128.patch](patches/go-diskfs-v1.9.6-inode128.patch)，支持读取 classic 128B inode（`persist.img` 完整解出 32 文件 / 13 目录）。
  - **规避 Windows `MAX_PATH` 导致长中文路径 EROFS 解包失败（`system_dlkm_a.img`）**：路径超过 80 字符时自动改用同盘短暂存目录 `<盘符>:\of-etmp\e*` 解压再原子移回，`system_dlkm_a.img` 在深层中文工程路径下完整解出 213 文件 / 71 目录。
  - **修正 `.ko` `vermagic` 的 Android GKI KMI 兼容规则**：同一 `<major>.<minor>-androidXX-N` 代际允许 patch 号差异（如 `6.6.57-android15-8` 与 `6.6.118-android15-8`），并兼容省略 GKI 后缀的同 `major.minor` 驱动模块；消除官方 `vendor_dlkm_a`（392 个）与 `vendor_boot`（429 个）全部误报。
  - **修正刷前预检 `preflight` 对双格式 `fstab.qcom` 的红灯误报**：按挂载点聚合并仅检查 `logical` / 系统只读分区，不再把高通/小米同时声明 `ext4` + `erofs` 双行的官方 `fstab.qcom` 或 `/persist`、`/dsp`、`/rescue` 等物理可写分区误判为红灯阻断。
- **审计任务单中低优先级加固项**：
  - `scheme_runner`：断点续做校验目录非空（#32）。
  - `f2fs`：递归深度上限 64 层（#34）。
  - `erofs_safehost`：递归深度上限 64 层与累计 128 GiB 复制上限（#39）。
  - `service.go`：`projectLocks` 超 256 项时自动回收空闲锁（#49）。
  - `devicelog/adb.go`：TCP shell 只读输出超过 2 MiB 明确报错防静默截断（#56）。
  - `erofslab`：拦截输出镜像位于源工作树内与特殊管道/设备文件（#58）。
  - `deviceLog.ts`：实时抓取中禁止混入离线日志回放，强开 ADB 诊断补齐 `targetSerial` 守卫（#46）。

## [2.0.2] - 2026-12-28

### Fixed
- **前端看板保存链与并发守卫**：
  - 统一文本配置、发布说明字段、机型代号与撤销/重做走 `portingMutationSeq` + 自动保存串行链路；切换/新建看板前等待飞行中保存完成；`ensurePortingLoaded` 与 `onPortingUpdated` 保护本地未保存编辑不被整板覆盖。
  - 修复 `compare-to-porting` 与配方确认导入的重复点击/串行保存保护；为 `PropEditor` 全部异步读写操作补齐 `workTree` 上下文守卫并支持快速预设失败重试；为远程 Payload 与 ADB 设备详情/应用审计补齐上下文绑定；重渲染时自动关闭残留右键菜单。
- **应用层并发、死锁与锁保护**：
  - `PullDeviceConfigForDiff` 补齐 `IsLocal`/路径穿越与非法字符校验；批量方案与纯瘦身重打加单槽防重，消除 2-worker 队列嵌套死锁；`RunWorkTreeSlimAndRepack` 等待回打包终态后汇报真实成败。
  - 移植看板增加看板级运行互斥、卡片项目锁（`lockProjectContext` 解析符号链接并支持取消）、按 `boardID` 精确取消任务且仅由 runner 落盘状态；`persistBoard` 读失败不再用旧板覆盖并发修改；快照 `Commit`/`RecordBeforeWrite` 失败立即中止上报。
  - 恢复出厂/下载更新/安装更新统一锁保护并加原子防重标志；禁止删除运行中任务占用的断点；`smart_unpack` 全部失败与未知移植卡片改为报错返回；`AutoFixCrossFSFstab` 按实际成功文件数汇报。
- **核心引擎畸形镜像与安全加固**：
  - EROFS 目录项拦截路径分隔符/空字符与越界映射；`sysmodule` 清洗分区名与相对路径；`bootimg/unpack` 与 OPPO QC/MTK/OPS 拦截预存符号链接；`ofp-manifest.json` 权限收紧至 `0600`。
  - `vendor_boot` v4 拦截片段重叠/超量（上限 4096）并限制总字节；`cpio` 硬链接共享只读切片防内存放大；`payload` 限制 manifest 分区/操作总数、汇总 extent 估算并设 128 GiB 上限、核对远程 `Content-Range`、限制 `xz` stderr 为 16 KiB、查重构建分区名；`superimage` 拦截物理区间重叠；`fastboot` 限制 tar 条目数并拦截 GNU sparse；`samsung/odin` 为成员解压设上限并检查 `Close` 错误；`sparse` DONT_CARE CRC 循环支持取消。
  - `semantic` 与 `bootanim_builder` 在解码前校验图片宽高上限防 OOM；`porting/snapshot` 回滚校验路径合法性并防删符号链接；`porting/ops` 转义导出 `.bat`/`.sh` 文件名并拒绝危险特殊字符；`updater` 拒绝 zip 重复/大小写冲突条目；`fsctx` 扫描缓冲扩至 2 MiB；`executil` 默认输出上限 16 MiB；`applog.Subscribe` 检查关闭状态。

## [2.0.1] - 2026-12-28

### Fixed
- **核心引擎与补丁/镜像处理**：
  - 双包差异导出无损模块改为流式写入，彻底消除 >2 MiB 文件截断或写入 0 字节的问题，并升级为标准 Magisk/KernelSU/APatch `update-binary`（`install_module`）与流式 SHA-256；转为移植规则改为单遍索引，避免将读取异常误判为删除文件。
  - 修复工作树外部改动体检在 SAR 分区路径上的前缀误裁、Windows 转义文件名还原与正则 SELinux 上下文查询；修复 `.ko` 内核模块 `vermagic` 的完整 GKI 跨代校验与文件名展示；为 `dtbo.img` 解析增加条目大小与文件越界保护，防大畸形文件 OOM。
  - 重写 GIF 转开机动画 ZIP 为全画布合成并支持 `DisposalBackground`/`DisposalPrevious`，流式写入 `zip.Store`、自动净化输出文件名与自然排序，截断超 600 帧时如实提示。
  - 完善刷前防卡米预检：补齐 `fstab` 跨文件系统扫描（不匹配标红）、区分未检镜像与通过状态、校验 `lzma*`/`zstd*` 前缀压缩算法。
  - 修复 Android 内核双空格 `avc:  denied` 漏检、日志行号丢失、跨年/时钟跳变耗时计算、Windows 正斜杠路径与设备序列号脱敏，以及只读拉取实机文件时错误文本被当成配置写入的问题。
  - 强开 ADB 调试清理补齐 `ro.build.type=userdebug`、`persist.sys.usb.config`、SAR 路径与 `init.rc` 注入块，并暴露删文件失败错误。
  - 移植看板 ELF `.so` 依赖体检改为区分 `arm64`/`arm` 架构索引、扫描上限提升至 4000 并汇报截断；精简应用反向依赖检查改为整词匹配并跳过符号链接。
- **应用服务与并发安全**：
  - 实现移植看板卡片断点（`pauseBeforeRun`）执行前暂停并在单卡继续时正确前进；修复看板「停止执行」精确取消 `porting_run` 任务；重写看板克隆保留本地解包路径与检视快照；补全自动发布说明的精简/特性/VINTF/AVB 风险审计。
  - 加固「工作树归档释放空间」：增加运行中任务保护、`workspaceMu` 锁、目录所有权严格校验（消除路径前缀绕过）与符号链接拦截。
  - 修复 AVB 分区大小守卫误将 4 KiB `vbmeta.img` 与 64 MiB 分区对比的问题，改为读取实际 `avb.InspectImage` 分区尺寸并扣除 Footer 预留；批量 `vbmeta` 链式重签增加校验与失败临时目录自动清理。
  - 修复 Super 空间预演扣除 `FirstSector`、校验分组上限并消除 0 字节槽位重复计算；修复「纯瘦身并原格式回打包」项目加锁与输出命名；修复方案批量执行等待子任务终态以汇总真实成败；修复 `readDataJSON`/`writeDataJSON` 并发原子写入与无线 ADB/最近文件写入错误回传。
- **前端工作流、交互与视觉修复**：
  - 修复双包对比→移植看板（自动加载看板并同时注入文件规则与 Prop 规则）、拉取实机配置→双包对比、跨文件系统 fstab 修补后自动刷新、精简+回打包任务状态联动、批量 AVB 重签进度与结果展示，以及搜索/右侧检查器跳转各工具子页。
  - 修复移植看板卡片断点徽章显示、ELF `.so` 体检默认根目录解析、切换/克隆看板时重置撤销栈与瞬态状态；修复 Prop 组合预设异常时同步刷新防哈希过期；修复批量方案运行状态与明细展开。
  - 清理项目树右键菜单全局监听泄漏并支持 `Escape`/滚动关闭与边界钳制，补齐 Boot/Vendor_Boot/Fastboot 节点右键操作与快速跳转入口；完善恢复出厂设置与切源时的全量前端状态重置。
  - 修复侧栏窄屏媒体查询优先级与 150% DPI 下看板列高度冲突，将硬编码暗色提示色替换为可访问的 MD3 语义 token，并整理 ADB 日志页双行紧凑工具栏。

## [2.0.0] - 2026-12-28

### Added
- **整包、OTA 与双包对比（A1 / A3 / A4）**：
  - 深度双包差异对比支持勾选条目一键导出无损 Magisk / KernelSU / APatch 补丁模块 ZIP，或直接转为移植看板文件补丁与 Prop 合并规则。
  - 预装应用精简支持「纯瘦身并原格式回打包」一条龙操作。
  - Payload.bin 体检支持导出包含分区大小、编码、声明 SHA-256 与增量 OTA 提醒的 Markdown 清单。
- **分区、Super、Boot 与硬件体检（B1–B5）**：
  - 回打包成品支持一键模拟放入 `super.img` 空间预演并计算体积增减差值与超限提示。
  - 跨文件系统转换（`ext4 ↔ EROFS`）提醒条新增「一键联动修补 fstab」自动扫描并同步更新目标挂载点。
  - 已解包分区工程新增「外部改动体检」，对照 `fsctx` 基线自动识别资源管理器手动增删的文件与缺失标签。
  - Boot 与 Vendor_Boot 工作台新增 `.ko` 内核驱动 ELF `.modinfo`（`vermagic`）版本匹配体检。
  - 分区工作台新增 `dtbo.img`（`0xd7b7ab1e`）只读头部与设备树叠加表体检。
- **改包、精简、语义与安全清理（C1–C5）**：
  - 预装应用精简新增删前反向依赖风险检查（跨 UAD-ng 依赖元数据与 `/etc/*.xml`、`.rc` 引用）。
  - Prop 编辑器新增「一键安全组合预设」（高刷提示、降日志噪、30 级媒体音量、Camera HAL3）并记录可撤销修订历史。
  - 语义资源套件新增「从 GIF / PNG 序列一键生成 STORE 开机动画 ZIP」（严格 `zip.Store` 零压缩防止黑屏）。
  - 通用无损模块 ZIP 导出新增打包前目录树预览与嵌套路径重复校验。
  - 强开 ADB 面板新增「发布前安全体检 / 一键清理调试标志」（还原 `ro.adb.secure=1`、`ro.debuggable=0`、`ro.build.type=user` 并移除 `permissive` 标记）。
- **AVB 与刷前防卡米预检（D1–D3）**：
  - 新增「刷前防卡米红黄绿灯总预检」面板，汇总检测 `shared_blocks`、EROFS 压缩算法兼容性、Super 空间预算、fstab 匹配与调试标志残留。
  - AVB 分区 Footer / 哈希更新新增「原分区大小上限校验」防越界提示。
  - 新增 `vbmeta` 多分区批量链式重签队列，一次性连续更新多个修改分区摘要并重签。
- **ADB 日志与排错效率升级（E1–E5）**：
  - 新增「导出脱敏排错求助报告 (.md)」，自动脱敏序列号、IMEI、MAC、IP、邮箱与本机用户名，包含高频排错诊断与开机耗时表。
  - SELinux 自动提取的 `.te` allow 规则新增高/中/低三级风险分级与安全警示（重点拦截 `unlabeled`、`execmem` 等高危项）。
  - 新增「只读拉取实机配置送去双包对比」（支持 `/system/build.prop`、`/vendor/build.prop`、`/vendor/etc/vintf/manifest.xml`）。
  - 新增无线 ADB 常用地址收藏历史与一键重连。
  - 开机与崩溃分析新增可视化「开机阶段耗时瀑布流」（`init → vold → Zygote → SurfaceFlinger → SystemServer → Boot Completed`）。
- **可视化移植看板进阶能力（F1–F5）**：
  - 工具栏新增全局「快照时间轴」抽屉，集中查看与一键回滚任意修改卡片快照。
  - 新增纯 Go `debug/elf` 动态库（`.so`）缺失 `DT_NEEDED` 依赖体检，并自动标注供体包中是否包含缺失库。
  - 执行看板时支持「■ 停止执行」实时中断，并支持为卡片勾选「执行前暂停确认（断点）」。
  - 发布说明卡片新增「自动汇总看板改动与风险」一键生成改动清单与发布前安全提醒。
  - 支持「克隆整个看板」与卡片抽屉内「复制此卡」。
- **厂商插件、自动化与桌面工作流体验（G1–G2 / H1–H4）**：
  - 拖入文件弹窗自动调用方案与厂商插件推荐引擎，高亮命中方案或推荐插件。
  - 自动化管线新增「批量选择多份固件执行」并生成批量对照 Markdown 报告。
  - 左侧项目树新增右键上下文菜单（Prop 编辑 / 回打包 / 外部改动体检 / 精简 / 打开目录），左右侧栏新增可拖拽调整宽度分隔条并持久化保存。
  - 全局 `Ctrl+K` 快捷搜索升级为跨工作区动态检索，同步搜索已解包分区、Boot/Vendor_Boot 工程、移植看板卡片与功能目录。
  - 工程空间管理新增「归档瘦身」（仅清理中间解包 `work/` 树、保留成品与上下文）与「最近处理过的固件包 / 镜像」快捷入口。

## [1.9.0] - 2026-12-28

### Changed
- **按方案 A（高密度紧致深色暖橙 IDE 版）重排全局布局与排版节奏**：
  - **顶栏与全宽 7 标签导航栏**：品牌与面包屑整合为紧凑双行；主标签栏提升为顶栏下方全宽单行 7 标签（`移植看板` / `工作台` / `整包 / OTA` / `分区 / Super` / `改包 / 注入` / `AVB 签名` / `ADB 日志`），低频辅助入口（`厂商插件` / `自动化管线` / `运行日志` / `设置`）收纳至标签栏最右侧图标组，不再溢出隐藏。
  - **左树与右检查器比例精修**：收窄左栏至 `224px`、右栏至 `286px`（卡片检查态 `332px`），左树激活节点改为左侧暖橙强调条 + 柔和橙底；右检查器属性改为无框清晰双列键值行；单工具页隐藏多余子工具栏。
  - **可视化移植看板清爽化重构**：将原先堆叠的 12 个工具按钮收敛为「单行标题/看板下拉切换 + 精简主操作条（类型胶囊 · `配置检查` · `分享配方` · `▶ 运行全部`）」与可折叠「更多操作」抽屉（重命名/类型/搜索/撤销重做/组合收藏/导入/删除）；卡片去掉拥挤副标题堆积，改为「标题 + 类型胶囊 + 状态徽章 + 悬停微操作 + 选中态橙色高亮边框」，并仅在存在 Super 数据或执行/失败状态时显示底部状态条。
  - **紧凑底栏日志台与状态条**：日志台过滤胶囊高亮改为暖橙填充，`全部 / INFO / WARN / ERROR / DEBUG` 直观清晰，统计与图标按钮右对齐，底部状态栏压缩至 `26px` 释放更多中区可视空间。

## [1.8.1] - 2026-12-28

### Fixed
- **IDE 四区骨架与死按钮修复**：
  - 修复右栏检查器 `»` 折叠按钮、移植看板工具栏「运行全部」与右栏「校验配置」因 `querySelector` 单数绑定失效的问题；修复 SELinux 与强开 ADB 页 `data-nav="device_log"` 死链。
  - 移除右栏检查器 `[data-open-path]` 重复绑定，解决点击「打开目录 / 打开产物」弹出两个资源管理器的问题。
  - 修复移植看板折叠右栏后内嵌旧抽屉回流占领中区的问题；新建卡片及跨页发送 SELinux 规则时自动展开右栏；窄屏下关闭详情抽屉时同步收起浮层右栏。
- **双包对比与强开 ADB 防误写修复**：
  - 新增 `PickCompareArchive` 文件选择器与 `romdiff` `.zip` 归档清单扫描支持，打通 `.tgz / .tar.gz / .zip` 对比全流程；修正分类键名 `apk` 与 frontend 映射并补全 `media_asset` 分类。
  - 对比 KPI 卡片支持点击一键筛选状态，精确差异面板支持「一键复制」并自动滚动至可视区；移除列表路径强制红色样式。
  - 强开 ADB 拆分 `ramdisk_rescue` 目录与系统分区工作树目录，后端增加 Ramdisk 标志校验防止误写 `prop.default`；补全 Boot / Vendor_Boot ramdisk 下拉选择、模式双卡片、在线机型代号填入与属性实时预览；启动时预加载 `listForceADBPresets()`。
  - 移植看板 `modify_force_adb` 对齐前后端默认值（默认 `coloros_15_16` + 无损模块导出），非模块写入前自动创建快照以支持回滚；修复 `modify_selinux` 同时配置补丁文件与内联规则时忽略内联规则的问题。
- **防卡米回打包、ADB 日志与移植看板体验打磨**：
  - 独立回打包页（`mod-repack`）补充工作树下拉切换器与「恢复原格式」预设按钮；切换分区工程时自动重置跨文件系统预设防止误转格式；回打包预设按钮显示激活态。
  - 实时抓 logcat 时同步解锁「提取 SELinux 策略 (.te)」按钮；重抓或载入新回放日志时清理旧提取结果；SELinux 卡片补充「一键复制」、多看板去重合并与目标看板名提示；高频移植排错卡片支持点击带入日志搜索关键词；恢复默认词典与回滚快照增加二次确认。
  - 移植看板表单（发布说明 10.1 新字段、SELinux `inlineRules` 等）改为 `input` 静默更新避免失焦重绘吞掉按钮点击；后端 `ops.go` 与 `porting_recipe.go` 补全 10.1 新字段非空校验；Prop 统一代号输入持久化并优化 0 命中提示；运行底栏显示卡片标题与进度 `[已完成/总数]`。
- **桌面端使用习惯与浅色主题优化**：
  - 1280×720（150% DPI）下工作区标签栏增加滚轮横滚与左右翻页箭头按钮；优化右栏与底栏控制台默认展开阈值，`.of-bento-split` 改用 Container Query 按中区宽度自适应折行。
  - 完善 `render()` 滚动与折叠状态保持（左树、右检查器、看板横向滚动、标签栏与 `data-details-key`）；后台 `onPortingUpdated` 在打字跳过时置位补刷标记。
  - 补全 `Ctrl+B`（左栏）、`Ctrl+J`（底栏）、`Ctrl+Alt+B`（右栏）与 `Esc` 快捷键；通知 Toast 移至右上角避免遮挡搜索栏与标签页；修正浅色模式 Surface 色阶、Logo 对比度与设置页默认暖橙种子色 `#E87A24` 文案。
  - 左树预加载 `portingBoards`、兼容 `{ path, target }` 外部文件对象、修复 Fastboot 跨区双高亮、显示所属 `projectName` 并将空状态改为可点击入口；点击左树分区在编辑/回打包页内不再强制跳走。

## [1.8.0] - 2026-12-28

### Added
- **深度双包 / 目录差异对比（`romdiff`）**：
  - 变更条目自动按刷机语义归类（分区镜像 / Prop 属性 / VINTF XML / 脚本与 fstab / SELinux / APK·APEX / 原生库 `.so` / 资源媒体），提供分类与状态 Chips 筛选、关键词检索、体积增减差值（`DeltaBytes`）与可读差异提示（`DiffHint`）。
  - 对比过程中自动解析变更 `.prop` 文件的键值级增删改（`before → after`），在界面顶部汇总展示并同步写入 Markdown 报告。
  - 新增按需内容级精确对比（`InspectCompareFileDiff`），支持目录模式与压缩包模式（`.zip` / `.tgz` / `.tar.gz`）直接展开任意文本 / Prop / XML / fstab / rc / 脚本文件的 Git 风格红绿逐行 Unified Diff。
- **强开 ADB 调试注入套件（`forceadb` + 移植看板 `modify_force_adb` 卡片）**：
  - 内置 4 套常用调试预设：ColorOS 15/16（写入 `eng` 调试属性并自动移除 `ro.secureboot.lockstate`）、澎湃 HyperOS 2.0/2.2（统一多分区 `ro.build.product` / `ro.product.device` 代号防 `init` 拦截）、通用 `userdebug` 模式、Recovery/Boot Ramdisk 急救模式（最小改动修补 `prop.default`，可选追加 `init.rc` USB configfs 触发段）。
  - 支持直接修改分区工作树或无损导出 Magisk / KernelSU / APatch 模块 ZIP（`system.prop`），界面附显眼红色调试安全警告；并在 ADB 设备页新增「强开 ADB 分层体检」（`DiagnoseDeviceForceADB`），精准区分 Prop / `adbd` 层与 USB Gadget 枚举层阻塞原因。
- **防卡米镜像体检与回打包护栏**：
  - 镜像极速识别（`imgengine.InspectImage`）新增 ext4 `shared_blocks`（`0x4000`）只读标志检测与未压缩 EROFS 提醒，防止直接 rw 挂载失败或撑爆 `super`。
  - 分区回打包新增 `EROFS lz4hc,4 省空间` 与 `转 ext4 兼容老机型` 一键防卡米预设、非 `lz4hc` 压缩算法风险提示；Super 重组与移植分区取舍新增超限瘦身指引；Boot v3/v4 与 AVB Footer 签名页新增原分区大小对齐与属性核对提醒。
- **ADB 日志排错与 SELinux 策略自动提取升级**：
  - 日志分析自动匹配 8 类高频移植 / 卡米故障特征（`fs_mgr` / `shared_blocks`、`ServiceManager` / `package_native` / `/odm/etc/build.prop`、VINTF HAL 冲突、`audio_policy_configuration.xml`、`BPF_CGROUP` / `AppZygote`、AVB / dm-verity、SELinux 等）并给出可操作排错建议。
  - 新增 `avc: denied` 一键合并去重生成 `.te` `allow` 规则（`ExtractSELinuxRulesFromDeviceLogs` / `ExportSELinuxRulesDialog`），支持预览、导出文件及一键发送至移植看板「SELinux 处理」卡片内联策略框。
- **移植看板高频工作流增强**：
  - 线刷包导出卡片新增「A/B 保底仅刷非活动槽位 + 自动生成回滚脚本」开关，额外输出 `flash_inactive_slot.bat/.sh`（自动探测 `current-slot` 仅刷对侧槽位并保留原槽位保底）与 `rollback_original.bat/.sh`。
  - Prop 合并卡片新增「身份组全留目标 (`ro.product.*` / `fingerprint`)」与「一键统一各分区机型代号」快捷操作；文件补丁卡片新增「单功能移植模板（AON 套路）」快捷插入；发布说明卡片补全所需官方底包版本、SELinux 状态、暂不修复/限制项、刷入步骤与回退救砖说明标准字段。

## [1.7.0] - 2026-12-28

### Changed
- **深色 MD3 暖橙 IDE 化四区工作台换版（纯 UI 重构，零后端逻辑变更）**：
  - **深色 MD3 + 暖橙种子色主题体系**：默认启用暖橙种子色（`#E87A24`）驱动的 HCT 莫奈深色配色，构建完整 Tonal Surface 分层（`surface-container-lowest` 至 `highest`）、16px 圆角卡片规范、Filled / Tonal / Outlined 按钮分级、MD3 开关与 Chips，以及全量颜色/圆角/间距 CSS Token；支持在设置中自由切换浅色、系统色或自定义种子色，并提供一键恢复「默认暖橙深色」。
  - **左栏（项目 / 分区树，可折叠）**：聚合展示当前移植输入源（供体包 / 底包 / GSI）、已解包分区树（`system` / `vendor` / `boot` / `vendor_boot` 等，附文件系统与大小标签）、线刷包工程与外部文件，支持关键字筛选与底部工作区存储占用条；点击分区直接切换活动工程并在中区打开对应编辑器（Prop 联动编辑 / Boot 工作台 / 线刷包面板）。
  - **中区（工作区标签页）**：顶部可横向滚动标签栏无缝承接全部现有页面（移植看板 / 工作台 / 整包 OTA / 分区 Super / 改包注入 / AVB 签名 / 厂商插件 / ADB 日志 / 自动化 / 运行日志 / 设置）与子工具切换胶囊；移植看板保持四列（输入 / 决策 / 修改 / 输出）自由编排与拖拽，不锁流程。
  - **右栏（属性检查器，可折叠）**：上下文联动展示当前选中对象——在「移植看板」选中卡片时直接承载完整卡片参数编辑、单卡运行、回滚与分享操作；在其他页面展示当前分区 / 引导镜像 / 工程属性、快捷编辑入口与三层生效打包参数来源。
  - **底栏（全局日志控制台，可折叠）**：紧贴底部状态栏上方常驻可折叠实时日志台，支持 `全部 / INFO / WARN / ERROR / DEBUG` 级别 Chips 过滤、清空视图与直达完整运行日志页。
  - **150% DPI 与窄窗口适配**：左右栏与底栏均可一键折叠并持久化布局偏好；窄屏下左右栏自动切为浮层抽屉避免挤压中区，顶栏快捷搜索与控件自动折行无溢出。

## [1.6.5] - 2026-12-28

### Fixed
- **前端 UI、样式与交互修复（15 项）**：
  - 修复窄窗 / 150% DPI 下顶栏换行后 `Ctrl+K` 快捷搜索下拉框被左裁剪的问题；为「工作台总览」右侧窄栏操作留痕日志视图增加紧凑双行排版并开启横向滚动，解决日志消息列被挤压至 `0px` 不可见的问题。
  - 为 `.md3-dialog` 与 `.of-toast-stack` 补充视口最大高度与垂直滚动，避免小屏下弹窗按钮或超长错误横幅溢出屏幕；修正移植看板列与详情抽屉在 `860×560` / 150% DPI 下的高度冲突及窄屏堆叠样式。
  - 补全缺失的 `.of-alert-warn`、`.of-kanban-tab-title`、`.of-kanban-card-title` 样式类；为 `PropEditor` 联动提醒分页按钮补充 MD3 按钮样式；修正 Boot / Vendor_Boot `cmdline` 输入框单列折叠撑破网格（`span 2` → `1 / -1`）；修复浅色模式下移植分享图 Canvas 列边框不可见的问题。
  - 补齐全部 5 个弹窗（关闭确认、恢复默认、恢复出厂、诊断包导出、移植分享）的 `Escape` 键与遮罩点击关闭支持；修复浮动 Toast 退场 `180ms` 定时器竞态误删新通知的问题。
  - 修复 ADB 设备日志实时抓取后分析/重译/导出 4 个按钮永久灰显的问题；修复 ADB 应用审计搜索每次击键重建整页日志视图的卡顿，改为局部更新表格行；修复移植看板 3 个搜索框中文输入法（IME）上屏不触发筛选及光标跳尾的问题。
  - 修复移植看板 450ms 自动保存无条件重绘清空正在输入的抽屉文本框及并发保存覆盖新编辑的竞态；修复托盘「检查更新」绕过 `switchZone` 泄露旧日志视图及设置页异步清理统计打断锚点滚动的问题；移植分享弹窗打开时不再被全局文件拖放弹窗遮挡。
- **后端核心、托盘与并发可靠性修复（12 项）**：
  - 修复移植看板解包 `.tgz` 线刷包参数传错导致把 `.tgz` 文件路径当作输出目录而必败的问题；修复线刷 `.zip` 被误判为 `sdat_zip` 且将非 sdat `.img` 传入 `RunSdatZipBatch` 的问题。
  - 修复移植任务或方案 AVB 签名运行期间退出程序时 `Service.Shutdown` 与任务线程之间的 `workspaceMu` AB-BA 死锁。
  - 修复移植看板导出分区镜像使用 `os.ReadFile` 整文件读入内存导致多 GB `super.img` OOM 崩溃的问题（改用流式复制）；修复 `InspectInputSource` 给 `super.img` 内逻辑分区全部赋予 `super.img` 路径导致导出重复打包 N 份 `super.img` 的问题，并在导出汇总层按规范路径去重。
  - 修复诊断包脱敏函数 `replaceAllFold` 在含变长大小写 Unicode 字符时的越界 panic 与 UTF-8 截断风险。
  - 修复托盘 `hideToTrayInternal` 与 `isWindowHidden` 之间的隐藏状态竞态，按当前进程 PID 精确匹配窗口避免多便携实例串窗。
  - 修复迁移包导入直接替换 `s.settingsMgr` 指针导致的并发数据竞态及旧版迁移包静默关闭托盘行为开关的问题；移植配方导出补充剥离 `targetRoot` 本机路径；配方文件保存对话框取消时不再提前递增看板版本号与变更日志；方案管线全步骤被跳过（0 步执行）时正确将断点标记为失败而非 100% 完成。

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
