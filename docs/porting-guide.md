# 移植 / 官改 / 开包：操作与流程原理

本文档持续补充。内容来自酷安公开帖子的真实记录，每节标注来源；没搜到的明确写未找到，不凭常识补。工具只负责解包、修改、打包，产物能不能刷由使用方结合目标机判断。

## 1. 同品牌 / 近同系跨机型移植

- 努比亚 Z60 Ultra 领先版移植到 Z60 Ultra：只刷 `super.img`、`vbmeta_system.img`、`vbmeta.img`；`boot`/`init_boot`/`vendor_boot`/`recovery` 必须用目标机原版。刷法为解锁后 `fastboot flash super/vbmeta_system/vbmeta`，`fastboot -w` 清数据，重启。保留 EROFS 不转 ext4，作者理由是更稳定、只读防删系统文件、压缩省空间。回退刷原版三镜像并清数据。来源：《【移植包】努比亚Z60U领先版 移植 Z60Ultra》https://coolapkdemo.123741.xyz/feed/75754471
- 华为 MatePad 11.5S 移植 MatePad Pro 13.2：删 `system/vendor/product/odm/odm_dlkm/vbmeta_system/vbmeta_vendor` 并清 `userdata/cache` 后刷移植包 super；或先刷原厂大版本后只刷 super，保留原厂 kernel/vendor_boot。已知问题：相机启动退出、应用双开/PC 引擎/智慧多窗等不支持。来源：《华为MatePad11.5S 移植 MatePad Pro 13.2 2025款鸿蒙4.3》https://coolapkdemo.123741.xyz/feed/75799571
- 未找到：同品牌跨机型从解包、替换分区到打包的完整制作教程帖；现有帖多为发布包刷法与分区取舍。

## 2. 跨品牌官改 / 移植

- OPlus 移植 HyperOS AON 功能：一加 15 上移植小米 17 Pro Max 的 AON，步骤包括移植 init（去小米 AON 服务/驱动）、vendor 移植到 odm、改 `odm/etc/vintf/manifest_oplus_aon.xml` 的 interface、加 `libmi_aon_vendor.so`/`libmi_aon.so`、加 AONService 与权限 xml、改 `ro.build.version.incremental`、加 `fod.xml` 并移植 fod 目录。来源：《OPlus移植HyperOS3 AON功能教程》https://coolapkdemo.123741.xyz/feed/75803472
- ColorOS 17 通刷：高通全系、底包安卓 14/15/16，保留各自底包只刷 super 与 vbmeta_system，`fastboot -w` 清数据。已知问题含小米 13 系列指纹、部分底包重启、Vivo 相机；更新记录逐版列指纹/相机/充电/面部识别等修复。来源：《ColorOS 17.0 通刷包（高通全系）》https://coolapkdemo.123741.xyz/feed/74207279
- ColorOS 17 Beta2：super 内含 system/system_ext/product/odm/vendor；问题含指纹图标位置偏上、NFC、面容、微信无指纹支付、相机闪退录像不可用；评论称面容可用修复模块、刷 vbmeta 需关闭校验。来源：《【已更新Beta2】ColorOS17移植包》https://coolapkdemo.123741.xyz/feed/75749537
- OriginOS 7 移植：修复多项 SELinux 审计日志但仍为 Permissive；修指纹逻辑、相机、充电提示、自动亮度、面部识别。已知问题：SELinux 非 Enforcing、光线传感器偶发失效、通知横幅与息屏图标不全。来源：《OriginOS7移植包》https://coolapkdemo.123741.xyz/feed/75782716
- Flyme 移植红米 K70 Pro：供体魅族 21 Pro，必须先刷指定 HyperOS 底包并清数据，SELinux Permissive；问题含指纹慢/失败率、面部识别、刷新率、相机、充电，相机需配合模块。来源：《红米K70Pro Flyme 12移植包》https://coolapkdemo.123741.xyz/feed/75753973
- 5G-A 排查：Flyme 移植后无 5G-A，先查底包 modem/基带版本，再查 `vendor/etc/vintf/manifest` 中 telephony HAL 版本与 framework 匹配。来源：《Flyme移植包5G-A图标不显示排查》https://coolapkdemo.123741.xyz/feed/75795193
- 未找到：One UI 跨品牌官改实质帖；framework 适配系统化教程（仅 AON、5G-A 等单点）。

## 3. GSI 通刷

- 华为刷 GSI：刷 TWRP、格式化 data、刷 disable-verity、刷 GSI system.img、刷 Magisk；选包 arm64、A/B、vndklite。来源：《华为手机刷GSI教程》https://coolapkdemo.123741.xyz/feed/75779124
- 华为智选开 GSI：`fastboot flash system` GSI 镜像后 `fastboot -w`；选包 arm64_ab；修法含改 `ro.build.version.sdk`、刷 vbmeta 关闭 AVB 校验、Treble 设置关强制加密。来源：《华为智选手机开GSI教程》https://coolapkdemo.123741.xyz/feed/75313636
- GSI 外放无声：查 vendor 与 system 两侧 `audio_policy_configuration.xml` 冲突，删 system 侧同名文件或改 vendor 侧 output 路由，重启 audioserver；MTK 机型另查 `audio_device.xml`。来源：《GSI外放无声修复》https://coolapkdemo.123741.xyz/feed/75501833
- 未找到：phh 设置逐项修法帖。

## 4. 开包 / 解包打包

- Cervine Kitchen：支持 payload.bin、super.img、EROFS/ext4 解包打包、vbmeta 关闭校验、boot 解包；评论区确认 lpmake 打包 super 的 metadata 默认 65536。来源：《Cervine Kitchen 开包工具》https://coolapkdemo.123741.xyz/feed/75714276
- erofs 工具：`extract.erofs` 解包、`mkfs.erofs` 打包；坑：打包需指定压缩算法 lz4hc，否则开机卡 logo。来源：《erofs解包打包工具》https://coolapkdemo.123741.xyz/feed/75593326
- DNA 工具箱流程：导入原包 → 选分区 → 解包 → 改文件 → 重新打包 → 刷入验证。来源：《DNA工具箱使用教程》https://coolapkdemo.123741.xyz/feed/75312734
- super 打包参数：lpmake `--metadata-size 65536`、`--super-name super`、`--device super:<物理大小>`；报 metadata too small 时加大 metadata 或删分区；动态分区总大小不能超过 super 物理大小。来源：《卡刷包super打包问题》https://coolapkdemo.123741.xyz/feed/75753521
- 未找到：payload 增量包、ext4 共享块等深坑专帖。

## 5. prop / VINTF / AVB

- prop 实改例：`ro.build.version.incremental`（AON 移植）、`ro.build.version.sdk`（GSI）。来源同第 2、3 节对应帖。
- VINTF 实改例：改 `odm/etc/vintf/manifest_oplus_aon.xml` 的 interface；查 `vendor/etc/vintf/manifest` 的 telephony HAL 版本。来源同第 2 节对应帖。
- AVB/vbmeta：多帖做法为刷 vbmeta 关闭校验；工具帖提供 vbmeta 关闭/修复校验功能。来源同第 2、3、4 节对应帖。
- 未找到：fstab 具体改法帖；AVB 签名/hash footer 专帖。

## 6. 发布移植包通常写的信息

据上述发布帖实际字段归纳：供体机型/版本与目标机型/底包版本；刷法命令与是否清数据；已知问题清单（相机/指纹/面容/NFC/SELinux/传感器逐项）；救砖/回退方法；按版本的更新与修复记录。

## 7. 持续补充规则

后续每补充一节，先去酷安搜真实帖子（全站，不限话题），写清操作、原理与来源链接；搜不到的写未找到，不编。注明补充日期。
