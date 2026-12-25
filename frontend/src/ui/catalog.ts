import type { BootAnimDesc } from '../types/models';

export type NavZone = 'projects' | 'device_log' | 'schemes' | 'settings' | 'app_logs';
export type ProjectSubTab = 'overview' | 'packages' | 'partitions' | 'edit' | 'verify' | 'plugins';

export interface FeatureShortcut {
  id: string;
  title: string;
  groupLabel: string;
  zone: NavZone;
  tab?: ProjectSubTab;
  anchor?: string;
  keywords: string;
}

export const PROJECT_SUBTABS: { id: ProjectSubTab; label: string; desc: string }[] = [
  { id: 'overview', label: '工作台总览', desc: '快捷入口 · 断点 · 空间' },
  { id: 'packages', label: '整包与 OTA', desc: '线刷包 · OTA · sdat · 对比' },
  { id: 'partitions', label: '分区与 Super', desc: '解包 · 回打包 · Super · Boot' },
  { id: 'edit', label: '改包与注入', desc: 'Prop · 精简 · 模块 · Root · 配方' },
  { id: 'verify', label: '预检与 AVB', desc: 'AVB 重签 · P5–P8 预检' },
  { id: 'plugins', label: '厂商插件', desc: '三星 · 华为 · OPPO 插件' },
];

export interface SectionToolDef {
  id: string;
  label: string;
}

export const SECTION_TOOLS: Record<Exclude<ProjectSubTab, 'overview'>, SectionToolDef[]> = {
  packages: [
    { id: 'mod-fastboot', label: '小米线刷包' },
    { id: 'mod-payload', label: 'OTA payload.bin' },
    { id: 'mod-sdat', label: 'sdat2img / .dat.br' },
    { id: 'mod-compare', label: '双包差异对比' },
  ],
  partitions: [
    { id: 'mod-unpack', label: '批量解包' },
    { id: 'mod-repack', label: '自定义回打包' },
    { id: 'mod-super', label: 'Super 动态分区' },
    { id: 'mod-boot-studio', label: 'Boot / Vendor_Boot' },
    { id: 'mod-browse', label: '只读浏览' },
    { id: 'mod-composite', label: '镜像分段' },
  ],
  edit: [
    { id: 'mod-prop', label: 'Prop 联动编辑' },
    { id: 'mod-debloat', label: '预装应用精简' },
    { id: 'mod-sysmodule', label: '通用模块导出' },
    { id: 'mod-root', label: '离线 Root 注入' },
    { id: 'mod-semantic', label: '开机动画 / 字体' },
    { id: 'mod-recipe', label: '修改配方' },
  ],
  verify: [
    { id: 'mod-avb', label: 'AVB 离线重签' },
    { id: 'mod-precheck-ext', label: '扩展预检 P5–P8' },
  ],
  plugins: [
    { id: 'mod-plugins', label: '三星 / 华为 / OPPO' },
    { id: 'mod-erofs-lab', label: 'EROFS 验证实验' },
  ],
};

export const FEATURE_DIRECTORY: FeatureShortcut[] = [
  {
    id: 'fastboot',
    title: '小米线刷包 (TGZ/ZIP/哈希库)',
    groupLabel: '整包与 OTA',
    zone: 'projects',
    tab: 'packages',
    anchor: 'mod-fastboot',
    keywords: 'xiaomi miui hyperos fastboot tgz zip 小米 线刷包 哈希 校验 脚本包',
  },
  {
    id: 'payload',
    title: 'OTA payload.bin 提取与结构生成',
    groupLabel: '整包与 OTA',
    zone: 'projects',
    tab: 'packages',
    anchor: 'mod-payload',
    keywords: 'payload ota bin zip xz crau 提取 解包 结构生成 卡刷包',
  },
  {
    id: 'remote-payload',
    title: '远程 URL 单分区直提 (HTTP Range payload.bin)',
    groupLabel: '整包与 OTA',
    zone: 'projects',
    tab: 'packages',
    anchor: 'mod-payload',
    keywords: 'remote payload url http range 远程 在线 单分区 直提 boot init_boot ota',
  },
  {
    id: 'sdat',
    title: 'sdat2img / img2sdat (.new.dat / .dat.br)',
    groupLabel: '整包与 OTA',
    zone: 'projects',
    tab: 'packages',
    anchor: 'mod-sdat',
    keywords: 'sdat sdat2img img2sdat new.dat dat.br brotli transfer.list 卡刷包 转换',
  },
  {
    id: 'compare',
    title: '双包对比 (Diff)',
    groupLabel: '整包与 OTA',
    zone: 'projects',
    tab: 'packages',
    anchor: 'mod-compare',
    keywords: 'diff compare 双包 对比 差异',
  },
  {
    id: 'unpack',
    title: '分区解包工作台 (批量/体检/ext4/EROFS)',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-unpack',
    keywords: 'unpack ext4 erofs sparse img 单分区 批量 解包 镜像 体检',
  },
  {
    id: 'f2fs',
    title: 'F2FS 镜像只读体检与提取',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-unpack',
    keywords: 'f2fs userdata metadata 提取 解包 只读 镜像',
  },
  {
    id: 'repack',
    title: '分区自定义回打包与 P2/P3 预检',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-repack',
    keywords: 'repack ext4 erofs p2 p3 selinux fs_config 回打包 预检 打包 压缩 扩容 sparse raw',
  },
  {
    id: 'cross-fs',
    title: '跨文件系统互转 (EROFS ↔ ext4)',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-repack',
    keywords: 'cross-fs erofs ext4 convert 互转 转换 可读写 压缩',
  },
  {
    id: 'super',
    title: 'super 动态分区批量拆合与多分区替换',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-super',
    keywords: 'super lpmake lpunpack p4 动态分区 拆合 重组 批量 多分区',
  },
  {
    id: 'boot-studio',
    title: 'Boot / Init_boot 镜像解包与回打包',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-boot-studio',
    keywords: 'boot init_boot ramdisk cpio kernel cmdline dtb lz4 gzip 解包 打包',
  },
  {
    id: 'vendor-boot',
    title: 'Vendor_Boot (v3/v4) 解包、bootconfig 与回打包',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-boot-studio',
    keywords: 'vendor_boot vndrboot v3 v4 bootconfig ramdisk table dlkm 解包 回打包',
  },
  {
    id: 'fstab',
    title: 'fstab 可视化修补 (去 AVB / 去加密 / FS 互转)',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-boot-studio',
    keywords: 'fstab avb fileencryption forceencrypt erofs ext4 修补 挂载表 加密',
  },
  {
    id: 'browse',
    title: '分区只读浏览 (文本/图片/开机动画)',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-browse',
    keywords: 'browse 只读 浏览 文件树 缩略图 壁纸 预览',
  },
  {
    id: 'composite',
    title: '镜像分段扫描与回写',
    groupLabel: '分区与镜像',
    zone: 'projects',
    tab: 'partitions',
    anchor: 'mod-composite',
    keywords: 'composite 分段 扫描 提取 回写',
  },
  {
    id: 'prop',
    title: 'Prop 可视化编辑、预设模板与联动提醒',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-prop',
    keywords: 'prop build.prop 属性 编辑 联动 地区 版本 预设 模板',
  },
  {
    id: 'debloat',
    title: '预装应用精简清单与 UAD-ng 百科 (Debloat)',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-debloat',
    keywords: 'debloat uad apk 精简 预装 删本体 模块 百科',
  },
  {
    id: 'sysmodule',
    title: '通用无损模块 ZIP 导出 (Magisk / KernelSU / APatch)',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-sysmodule',
    keywords: 'sysmodule magisk kernelsu ksu apatch module zip 通用模块 系统无损 差异导出 system.prop',
  },
  {
    id: 'root',
    title: '离线 Root 注入 (Magisk/KernelSU/APatch)',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-root',
    keywords: 'root magisk kernelsu ksu apatch boot init_boot 注入 修补',
  },
  {
    id: 'semantic',
    title: '语义编辑套件 (开机动画/字体/GApps/Odex)',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-semantic',
    keywords: 'bootanimation font gapps deodex odex vdex 开机动画 字体 谷歌 缩略图 壁纸',
  },
  {
    id: 'recipe',
    title: '修改配方保存、重放与批量改包',
    groupLabel: '改包与注入',
    zone: 'projects',
    tab: 'edit',
    anchor: 'mod-recipe',
    keywords: 'recipe batch 配方 重放 批量 改包',
  },
  {
    id: 'avb',
    title: 'AVB 离线重签与信任锚',
    groupLabel: '预检与签名',
    zone: 'projects',
    tab: 'verify',
    anchor: 'mod-avb',
    keywords: 'avb vbmeta sign rsa key 签名 重签 密钥 信任锚 p1',
  },
  {
    id: 'precheck-ext',
    title: '扩展预检套件 (P5–P8)',
    groupLabel: '预检与签名',
    zone: 'projects',
    tab: 'verify',
    anchor: 'mod-precheck-ext',
    keywords: 'precheck p5 p6 p7 p8 arb rollback knox testkey 预检 三星 内核',
  },
  {
    id: 'plugins',
    title: '厂商插件宿主 (三星/华为/OPPO OFP·OPS·OZIP)',
    groupLabel: '厂商插件',
    zone: 'projects',
    tab: 'plugins',
    anchor: 'mod-plugins',
    keywords: 'plugin samsung odin tar.md5 huawei update.app oppo ofp ops ozip super_map 插件 三星 华为 一加',
  },
  {
    id: 'erofs-lab',
    title: 'EROFS 三路线验证实验',
    groupLabel: '厂商插件',
    zone: 'projects',
    tab: 'plugins',
    anchor: 'mod-erofs-lab',
    keywords: 'erofs lab cygwin mingw 实验 压缩',
  },
  {
    id: 'checkpoints',
    title: '断点续做与工程操作留痕',
    groupLabel: '总览',
    zone: 'projects',
    tab: 'overview',
    anchor: 'mod-checkpoints',
    keywords: 'checkpoint resume audit 断点 续做 留痕 审计',
  },
  {
    id: 'storage',
    title: '工程空间管理与机型尾码速查',
    groupLabel: '总览',
    zone: 'projects',
    tab: 'overview',
    anchor: 'mod-storage',
    keywords: 'storage disk rom lookup 空间 管理 清理 机型 尾码 速查',
  },
  {
    id: 'device-log',
    title: 'ADB 设备日志与关键词翻译词典',
    groupLabel: '独立模块',
    zone: 'device_log',
    keywords: 'adb logcat dmesg crash bootloop 词典 翻译 设备 日志 无线调试',
  },
  {
    id: 'adb-app-audit',
    title: 'ADB 只读应用审计与 UAD-ng 无损精简模块',
    groupLabel: '独立模块',
    zone: 'device_log',
    anchor: 'mod-adb-app-audit',
    keywords: 'adb audit package uad uad-ng debloat 应用审计 精简 模块 pm list',
  },
  {
    id: 'schemes',
    title: '可配置方案与管线自动调度器',
    groupLabel: '独立模块',
    zone: 'schemes',
    keywords: 'scheme yaml pipeline 方案 管线 自动 调度 干跑',
  },
  {
    id: 'settings',
    title: '莫奈取色、深色模式、设置与恢复出厂',
    groupLabel: '独立模块',
    zone: 'settings',
    keywords: 'settings theme dark monet factory reset 设置 深色 莫奈 出厂 命名模板',
  },
  {
    id: 'app-logs',
    title: '程序运行日志',
    groupLabel: '独立模块',
    zone: 'app_logs',
    keywords: 'applog 运行日志 报错 诊断',
  },
];

export interface PrecheckRuleMeta {
  id: string;
  title: string;
  behavior: string;
}

export const PRECHECK_RULES_META: PrecheckRuleMeta[] = [
  { id: 'P1', title: 'AVB 链完整性', behavior: '核查签名链与分区摘要（新增拦截）' },
  { id: 'P2', title: 'SELinux 上下文完整性', behavior: '核查 SELinux 标签与推断值（新增拦截）' },
  { id: 'P3', title: 'fs_config 完整性', behavior: '核查 uid / gid / mode / capabilities（新增拦截）' },
  { id: 'P4', title: 'super 容量与 1 MiB 对齐', behavior: '组容量、A/B 半容量与 1 MiB 对齐（新增拦截）' },
  { id: 'P5', title: 'EROFS 内核兼容性', behavior: '压缩算法与 pcluster 核对内核版本（警告）' },
  { id: 'P6', title: 'ARB / Rollback Index', behavior: '低于基线拦截；设备值未读到标「未检」' },
  { id: 'P7', title: '三星专项 (Binary / Knox)', behavior: 'Binary 位对比与 Knox 熔断确认（未确认拦截）' },
  { id: 'P8', title: 'OTA 签名密钥检查', behavior: '检测 testkey 签名（警告）' },
];

export const BUILTIN_STEPS_DICT: Array<{ step: string; params: string; desc: string }> = [
  { step: 'unpack_package', params: 'format (auto = 自动识别)', desc: '整包拆为分区镜像组' },
  { step: 'for_each_partition', params: 'steps, filter', desc: '对每个或指定分区依次执行子步骤' },
  { step: 'unpack_image', params: '—（按分区格式自动分发）', desc: '单分区镜像解包为目录树' },
  { step: 'extract_context', params: '—', desc: '提取并锁定 fs_config / file_contexts / 原始大小 / 对齐' },
  { step: 'edit_prop', params: 'file, set', desc: '修改 prop 键值对并触发关联项提醒' },
  { step: 'debloat', params: 'list, mode (remove | module)', desc: '按清单精简预装应用' },
  { step: 'inject_root', params: 'type (magisk | kernelsu | apatch)', desc: '对 boot / init_boot 注入 root 方案' },
  { step: 'run_command', params: 'cmd, args, workdir', desc: '执行任意外部命令（不设白名单限制）' },
  { step: 'repack_image', params: 'partition', desc: '目录树回打包为分区镜像（上下文自动写回）' },
  { step: 'repack_super', params: '—（布局抄原包 lpdump）', desc: '逻辑分区重新合成为 super.img' },
  { step: 'sign_avb', params: 'key, mode (footer | vbmeta | flags)', desc: 'AVB 重签或重建 vbmeta' },
  { step: 'repack_package', params: 'format', desc: '分区镜像组合成整包（线刷包 / 脚本包等）' },
  { step: 'precheck', params: 'rules（空 = 全部）', desc: '执行 P1–P8 预检规则并与原包基线对比' },
  { step: 'verify_by_reunpack', params: '—', desc: '成品解回只读校验确保镜像不坏' },
  { step: 'export', params: 'dest, name_template', desc: '按命名模板输出成品到指定目录' },
];

export const SEED_PRESETS = ['#3B68FF', '#006A60', '#6750A4', '#984061', '#8F4C00', '#2E6C00'];

export interface BrowserPage {
  source: string;
  filesystem: string;
  sparse: boolean;
  directory: string;
  page: number;
  total: number;
  items: { name: string; kind: 'dir' | 'file' | 'link' | 'special'; size: number }[];
  file: string;
  text: string;
  imageDataUrl?: string;
  imageWidth?: number;
  imageHeight?: number;
  imageFormat?: string;
  bootAnimPreview?: BootAnimDesc;
}
