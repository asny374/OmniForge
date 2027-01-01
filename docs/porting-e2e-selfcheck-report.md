# OmniForge 跨品牌移植端到端链路自检记录

- **自检日期**：2027-01-01
- **验证基线**：`main`（包含本次任务单第 1–4 批补齐改动）
- **自动化回归入口**：`internal/app/porting_e2e_pipeline_windows_test.go`（`TestBatch4DonorBasePortingEndToEndPipelineAndArtifactSelfCheck`）
- **真机验证状态**：**未进行真机刷机与开机验证**（本环境无真机设备；以下所有结论均基于构造的等价真实格式样本与工具内离线产物自检）。

---

## 一、样本与环境

- **供体样本（等价模拟跨品牌供体，如 ColorOS）**：
  - `system.img`（真实 EROFS，经内嵌 `mkfs.erofs.exe` 生成并由 `extract.erofs.exe` 解包至 `03-已解包分区/system/{work,context}`，含 `etc/selinux/plat_sepolicy.cil`）
  - `product.img`（真实 EROFS，含供体标识文件 `donor_product_marker.txt`）
- **目标底包样本（等价模拟目标机底包，如小米底包）**：
  - `super.img`（真实动态分区镜像，由内嵌 `lpmake.exe` 构造，64 MiB，包含 `qti_dynamic_partitions_a/b` 分组及 `system_a` / `product_a` / `vendor_a`）
  - `vendor.img`（真实 EROFS，含底包标识文件 `base_vendor_marker.txt`）
  - `boot.img`（真实 Android Boot v3 镜像，含 gzip ramdisk）
  - `vbmeta.img`（真实 AVB2 签名镜像，使用测试 RSA-2048 密钥签发，内含 `boot` 与 `system` 两个 `HashDescriptor`）
- **内嵌 / 外部工具情况**：
  - `mkfs.erofs.exe` / `extract.erofs.exe` / `fsck.erofs.exe` / `lpmake.exe` / `lpdumps.exe`：OmniForge 内嵌工具仓自解压并 SHA-256 校验通过。
  - `aapt2.exe` / `zipalign.exe` / `apksigner.bat`：本机 Android SDK `build-tools 35.0.0` 已探测到；真实 `aapt2.exe compile` 已实测通过（本机未安装 JDK `java.exe`，因此 `apksigner.bat` / `magiskboot.exe` 完整链路使用确定性 helper 进程验证参数、环境变量传密与二次解包/验签逻辑，**未在真机与真实 `magiskboot.exe` / 真实 JDK `apksigner` 环境下运行**）。

---

## 二、逐步骤链路走通记录

| 阶段 | 卡片 / 模块 | 输入 | 输出 | 执行位置 | 自检结果 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 1. 供体与底包导入 | `CardInputDonor` + `CardInputBase` | `donor-coloros/`、`base-xiaomi/` | 写入两张卡片的 `inspection` 分区清单与 `SuperBudgetBytes` | **工具内自动完成** | 通过；完整识别 `system`、`product`、`vendor`、`boot`、`vbmeta`、`super` |
| 2. 分区取舍 | `CardDecisionPartitions` | 供体 vs 底包分区清单 | `system=donor`、`product=donor`、`vendor=base`、`boot=base`、`vbmeta=base` | **工具内完成**（用户配置决策，看板锁定执行） | 通过 |
| 3. 文件补丁 | `CardModifyFilePatch` | 外部补丁文件 `external-port-patch.conf` → `donor/system/work/etc/port_patch.conf` | 修改供体 `system` 工作树并提交快照 | **工具内自动完成**（支持快照回滚） | 通过 |
| 4. SELinux 补规则 | `CardModifySELinux` | 含重复项与多类 HAL 的真实格式 `avc: denied` 日志；仅勾选相机 HAL 规则，取消勾选 `untrusted_app` | 生成 CIL 语句写入 `etc/selinux/plat_sepolicy.cil` 并提交快照 | **工具内完成**（用户逐条勾选，默认不勾选） | 通过；仅已勾选规则落盘，未勾选规则未写入 |
| 5. 分区工作树回打包 + Super 重组 | `CardOutputSuper` | 经步骤 3/4 改动过的供体 `system` 工作树 + 供体 `product.img` + 底包 `vendor.img` + 底包 `super.img` | 自动调用 `executeErofsRepackLocked` 回打包修改后的 `system.img`，再调用内嵌 `lpmake.exe` 合成 `super.img`（67,108,864 B） | **工具内自动完成**（本次修补了原断点：原版未自动回打包已改工作树） | 通过 |
| 6. AVB 哈希更新与重签 | `CardOutputAVB` | 底包 `vbmeta.img` + 步骤 5 新产出的 `system.img` + 底包 `boot.img` + RSA-2048 密钥 | 自动匹配 `vbmeta` 中的 `HashDescriptor`，调用 `avb.SignWithPartitionHash` 更新 `boot` / `system` 哈希并重签 `vbmeta.img` | **工具内自动完成**（本次修补了原断点：原版仅 `SignStandalone` 未同步分区哈希） | 通过 |
| 7. Fastboot 线刷目录导出 | `CardOutputExportFastboot` | 步骤 5 的 `super.img`、步骤 6 的 `vbmeta.img`、底包 `boot.img` | `Xiaomi11-ColorOS17-E2E-fastboot/`（含 `images/{super.img, boot.img, vbmeta.img}`、`flash_all.bat`、`flash_all.sh`、`README-刷机说明.txt`） | **工具内自动完成**（自动去重已打入 `super.img` 的逻辑分区） | 通过 |
| 8. 解锁 BL / `fastbootd` 刷入 / 实机排障 | 导出目录与目标真机 | `flash_all.bat` + 数据线 + 目标设备 | 真机刷入、开机验证与抓取实机 `logcat`/`dmesg` | **仍需用户在外部手工完成** | **未真机验证** |

---

## 三、导出产物独立自检结果

1. **`super.img` 结构与解包自检**：
   - 使用内嵌 `lpdumps.exe` 解析导出的 `images/super.img`：退出码 `0`，分区清单包含 `system_a`、`product_a`、`vendor_a`，与分区取舍一致。
   - 使用 `superimage.Open` + `Extract` 从 `images/super.img` 解出三个逻辑分区：
     - `system_a.img` 经 `extract.erofs.exe` 解回后，验证 `etc/port_patch.conf`（内容 `PORT_PATCH=COLOROS17_ON_VENUS`）与 `etc/selinux/plat_sepolicy.cil` 中已勾选规则 `(allow hal_camera_default vendor_camera_prop (file (open read)))` 均完整存在，未勾选的 `untrusted_app` 规则不存在。
     - `product_a.img` 与供体 `product.img` 逐字节一致。
     - `vendor_a.img` 与底包 `vendor.img` 逐字节一致。
2. **`vbmeta.img` 签名与分区哈希对应自检**：
   - 使用 `avb.InspectImage` 解析导出的 `images/vbmeta.img`：`SignatureStatus == "valid"`，公钥 SHA-256 与签名密钥一致。
   - 使用 `avb.CheckHashes` 分别比对 `vbmeta.img` 中的 `boot` 与 `system` 两个 `HashDescriptor` 对导出目录 `images/boot.img` 及从 `images/super.img` 解出的 `system_a.img`：两项均返回 `Status == "match"`。
3. **Fastboot 目录自检**：
   - 确认 `images/super.img`、`images/boot.img`、`images/vbmeta.img`、`flash_all.bat`、`flash_all.sh` 均存在，且未在 `images/` 下重复拷贝已并入 `super.img` 的 `system.img` / `product.img` / `vendor.img`。

---

## 四、当前仍需用户外部手工完成的步骤与边界说明

工具不假装全自动，以下环节明确由使用方在工具外自行准备或完成：

1. **外部二进制与密钥准备**：
   - 若使用 `magiskboot` 引擎或 `aapt2` / `zipalign` / `apksigner` 工具链，需用户自行放置二进制或安装 Android SDK Build-Tools + JDK，并在「设置 → 外部工具链路径」确认路径。
   - APK 重签必须使用用户自备 keystore，工具不内置也不生成冒充原厂的签名。
2. **设备专属移植适配**：
   - 跨品牌机型涉及的内核适配、相机/传感器/指纹/音频/性能 HAL 专属二进制 `.so` 与配置文件排查、APK 源码/smali 反编译修改，需移植者按机型自行准备补丁并放入文件补丁/外部文件/脚本卡片。
   - 若供体包含底包 `super.img` 原布局中不存在的新增逻辑分区名（例如底包无 `my_product_a` / `my_stock_a`），当前 `CardOutputSuper` 基于底包 `super.img` 现有布局替换已有逻辑分区，新增分区槽位仍需使用外部 `lpmake` 参数或自定义脚本卡片构造自定义布局。
3. **刷机与真机验证**：
   - Bootloader 解锁、进入 `fastboot` / `fastbootd`、执行 `flash_all.bat`、防回滚（ARB）核对、刷后首次开机日志抓取与逐项排障，均需在真机外部手工完成。
