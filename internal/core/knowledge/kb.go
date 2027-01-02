// Package knowledge provides a read-only, searchable symptom-to-fix index
// distilled from ROM porting field notes (REQ-06). No auto-patching, no tutorials.
package knowledge

import (
	"fmt"
	"slices"
	"strings"
)

const (
	ConfidenceVerified   = "verified"
	ConfidenceUnverified = "unverified"
	ConfidenceDubious    = "存疑"
)

// CheckItem names one concrete artifact to inspect (prop key, file path, log keyword, or command).
type CheckItem struct {
	Kind  string `json:"kind"`  // prop | path | log | cmd
	Value string `json:"value"` // exact prop key, relative path, log keyword, or command
}

// Entry represents a single symptom-fix knowledge record (REQ-06).
type Entry struct {
	ID         string      `json:"id"`
	Symptom    string      `json:"symptom"`
	Area       string      `json:"area"`
	Checks     []CheckItem `json:"checks"`
	Fixes      []string    `json:"fixes"`
	Confidence string      `json:"confidence"` // verified | unverified | 存疑
	Source     string      `json:"source"`
	Keywords   []string    `json:"keywords,omitempty"`
	Markdown   string      `json:"markdown,omitempty"`
}

// SearchResult holds matching entries for a user query.
type SearchResult struct {
	Query      string  `json:"query"`
	TotalCount int     `json:"totalCount"`
	Items      []Entry `json:"items"`
}

var builtinEntries = []Entry{
	{
		ID:      "kb-5ga-mod-device",
		Symptom: "5G / 5G-A 开关缺失或信号图标异常（HyperOS / MIUI 跨区或移植）",
		Area:    "modem/prop",
		Checks: []CheckItem{
			{Kind: "prop", Value: "ro.product.mod_device"},
			{Kind: "path", Value: "product/etc/build.prop"},
			{Kind: "path", Value: "vendor/build.prop"},
			{Kind: "path", Value: "mi_ext/etc/build.prop"},
		},
		Fixes: []string{
			"检查 product/etc/build.prop 与 mi_ext/etc/build.prop 中 ro.product.mod_device 是否覆盖了底包机型后缀（如 _global / _pre_global）",
			"核对 prop 覆盖链末位生效值，使 ro.product.mod_device 与目标地区/基带能力一致",
		},
		Confidence: ConfidenceVerified,
		Source:     "HyperOS/MIUI 移植实践",
		Keywords:   []string{"5G", "5G-A", "5GA", "ro.product.mod_device", "信号", "运营商", "carrier"},
	},
	{
		ID:      "kb-fod-offset",
		Symptom: "屏下指纹（FOD）图标位置偏移或解锁区域错位",
		Area:    "fingerprint/display",
		Checks: []CheckItem{
			{Kind: "path", Value: "product/etc/device_features/"},
			{Kind: "path", Value: "vendor/etc/device_features/"},
			{Kind: "prop", Value: "persist.vendor.sys.fp.fod.location.X_Y"},
			{Kind: "prop", Value: "persist.vendor.sys.fp.fod.size.width_height"},
			{Kind: "path", Value: "product/overlay/"},
		},
		Fixes: []string{
			"比对底包与供体 device_features/*.xml 中 support_screen_fod / fod 坐标字段与分辨率配置",
			"检查 product/overlay 下 FOD 坐标覆盖资源（udfps / config_udfps_sensor_location）是否来自供体机型",
		},
		Confidence: ConfidenceVerified,
		Source:     "高通/联发科屏下指纹移植记录",
		Keywords:   []string{"指纹", "FOD", "udfps", "位置偏移", "错位", "fingerprint", "device_features"},
	},
	{
		ID:      "kb-auto-brightness",
		Symptom: "自动亮度曲线异常（过暗/闪烁/不随环境光调节）",
		Area:    "display/sensor",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor/etc/displayconfig/"},
			{Kind: "path", Value: "product/etc/displayconfig/"},
			{Kind: "path", Value: "vendor/overlay/"},
			{Kind: "log", Value: "AutomaticBrightnessController"},
		},
		Fixes: []string{
			"优先保留底包 vendor/etc/displayconfig/display_id_*.xml（亮度映射 LUT 与光感曲线）",
			"检查 framework-res overlay 中 config_autoBrightnessLevels / config_autoBrightnessLcdBacklightValues 是否被供体覆盖",
		},
		Confidence: ConfidenceVerified,
		Source:     "显示亮度曲线移植记录",
		Keywords:   []string{"自动亮度", "亮度曲线", "brightness", "displayconfig", "光感", "闪屏"},
	},
	{
		ID:      "kb-audio-policy-dup",
		Symptom: "开机后系统无声 / audioserver 反复重启",
		Area:    "audio/hal",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor/etc/audio_policy_configuration.xml"},
			{Kind: "path", Value: "odm/etc/audio_policy_configuration.xml"},
			{Kind: "path", Value: "vendor/etc/audio/audio_policy_configuration.xml"},
			{Kind: "log", Value: "audioserver"},
			{Kind: "log", Value: "AudioPolicyManager"},
		},
		Fixes: []string{
			"排查 vendor/etc 与 odm/etc 是否同时存在冲突或重复的 audio_policy_configuration.xml 及其子 include 文件",
			"核对 audioserver 日志中解析报错行，保留底包原版 audio_policy_configuration.xml 与 mixer_paths*.xml",
		},
		Confidence: ConfidenceVerified,
		Source:     "音频 HAL 排障记录",
		Keywords:   []string{"无声", "音频", "audio_policy_configuration.xml", "audioserver", "mixer_paths", "sound"},
	},
	{
		ID:      "kb-hyperos-force-adb",
		Symptom: "HyperOS / MIUI 移植后强开 ADB 无效或端口未拉起",
		Area:    "adb/usb",
		Checks: []CheckItem{
			{Kind: "path", Value: "product/etc/build.prop"},
			{Kind: "path", Value: "system/build.prop"},
			{Kind: "prop", Value: "persist.sys.usb.config"},
			{Kind: "prop", Value: "ro.adb.secure"},
			{Kind: "prop", Value: "ro.debuggable"},
			{Kind: "cmd", Value: "adb shell getprop sys.usb.config"},
		},
		Fixes: []string{
			"检查 product/etc/build.prop（优先级高于 system/build.prop）是否覆写了 persist.sys.usb.config 或 ro.adb.secure",
			"同步检查 init.usb.rc / vendor/etc/init/hw/init.*.usb.rc 中 USB gadget 配置与 adbd SELinux avc 记录",
		},
		Confidence: ConfidenceVerified,
		Source:     "HyperOS 强开 ADB 排障记录",
		Keywords:   []string{"HyperOS", "ADB", "强开", "persist.sys.usb.config", "product/build.prop", "adbd", "usb"},
	},
	{
		ID:      "kb-touch-bootprof",
		Symptom: "触摸延迟 / 开机阶段卡顿耗时定位",
		Area:    "kernel/input",
		Checks: []CheckItem{
			{Kind: "path", Value: "/proc/bootprof"},
			{Kind: "cmd", Value: "adb shell cat /proc/bootprof"},
			{Kind: "path", Value: "vendor/etc/idc/"},
			{Kind: "log", Value: "InputDispatcher"},
		},
		Fixes: []string{
			"抓取 /proc/bootprof 定位内核与 init 阶段耗时异常节点（驱动 probe / 固件加载超时）",
			"检查触摸 IC 固件（vendor/firmware/）与底包 .ko 驱动 vermagic 是否匹配",
		},
		Confidence: ConfidenceVerified,
		Source:     "MTK/高通开机与触控耗时排查",
		Keywords:   []string{"触摸延迟", "卡顿", "bootprof", "/proc/bootprof", "touch", "input", "开机慢"},
	},
	{
		ID:      "kb-notifications-aod",
		Symptom: "通知图标不全 / 息屏显示（AOD）异常或部分应用无角标",
		Area:    "framework/systemui",
		Checks: []CheckItem{
			{Kind: "path", Value: "product/etc/sysconfig/"},
			{Kind: "path", Value: "system_ext/priv-app/MiuiSystemUI/"},
			{Kind: "path", Value: "product/etc/device_features/"},
			{Kind: "prop", Value: "ro.miui.support_aod"},
		},
		Fixes: []string{
			"核对 framework / SystemUI 侧 Overlay（doze_always_on / config_dozeAlwaysOnDisplayAvailable）与 device_features 中 support_aod 开关",
			"检查 product/etc/sysconfig 下通知/推送白名单 XML 是否缺失或被精简",
		},
		Confidence: ConfidenceUnverified,
		Source:     "社区移植反馈汇总（因版本差异需实机复核）",
		Keywords:   []string{"通知", "AOD", "息屏显示", "framework", "SystemUI", "notification", "sysconfig"},
	},
	{
		ID:      "kb-erofs-mount-fail",
		Symptom: "EROFS 重打包后卡第一屏（挂载失败）",
		Area:    "fs/erofs",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor/etc/fstab.*"},
			{Kind: "path", Value: "vendor_boot/ramdisk/first_stage_ramdisk/"},
			{Kind: "log", Value: "erofs: failed to read superblock"},
			{Kind: "cmd", Value: "mkfs.erofs -zlz4hc,9"},
		},
		Fixes: []string{
			"确认 mkfs.erofs 显式传入内核支持的压缩算法（默认优先 -zlz4hc,9），老内核（<5.13）禁止 big pcluster (>4096)",
			"核对 first_stage_ramdisk 与 vendor/etc 下 fstab 的 fs_type 与实际镜像一致，跨 FS 转换时保留 ext4 回退行",
		},
		Confidence: ConfidenceVerified,
		Source:     "EROFS 回打包验收经验",
		Keywords:   []string{"EROFS", "lz4hc", "zstd", "lzma", "fstab", "第一屏", "卡米", "pcluster"},
	},
	{
		ID:      "kb-shared-blocks-ro",
		Symptom: "ext4 分区只读无法挂载 rw 或编辑后校验报错（shared_blocks）",
		Area:    "fs/ext4",
		Checks: []CheckItem{
			{Kind: "cmd", Value: "e2fsck -f -y -E unshare_blocks <partition>.img"},
			{Kind: "log", Value: "shared_blocks"},
		},
		Fixes: []string{
			"使用分区工作台「解除 shared_blocks」先清除 0x4000 标志并校验前后文件清单 digest 一致后再挂载或修改",
		},
		Confidence: ConfidenceVerified,
		Source:     "AOSP ext4 shared_blocks 排障",
		Keywords:   []string{"shared_blocks", "0x4000", "ext4", "只读", "unshare_blocks", "e2fsck"},
	},
	{
		ID:      "kb-vintf-hal-mismatch",
		Symptom: "跨版本移植后卡第二屏 / hwservicemanager 报 HAL 缺失或 VINTF 版本不兼容",
		Area:    "vintf/hal",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor/etc/vintf/manifest.xml"},
			{Kind: "path", Value: "vendor/etc/vintf/manifest/"},
			{Kind: "path", Value: "system/etc/vintf/compatibility_matrix*.xml"},
			{Kind: "log", Value: "VINTF"},
			{Kind: "log", Value: "hwservicemanager"},
		},
		Fixes: []string{
			"在移植看板 VINTF 对齐 diff 中筛查 matrix 要求但目标 manifest 缺失的 interface/instance",
			"逐项确认取供体或底包版本并仅改动目标 <hal> 节点，检查对应 .so 依赖是否存在（ELF 依赖扫描）",
		},
		Confidence: ConfidenceVerified,
		Source:     "VINTF 矩阵对齐经验",
		Keywords:   []string{"VINTF", "HAL", "manifest.xml", "compatibility_matrix", "hwservicemanager", "卡第二屏"},
	},
	{
		ID:      "kb-selinux-enforcing-camera",
		Symptom: "切 Enforcing 后相机黑屏或 HAL 服务反复崩溃",
		Area:    "selinux/camera",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor/etc/selinux/vendor_sepolicy.cil"},
			{Kind: "path", Value: "system/etc/selinux/plat_sepolicy.cil"},
			{Kind: "log", Value: "avc: denied"},
			{Kind: "log", Value: "hal_camera"},
		},
		Fixes: []string{
			"先在 Permissive 下复现相机操作并抓取完整 avc: denied 日志，进入 SELinux 闭环队列按域分类补齐策略",
			"确保 neverallow 冲突项不强制写入、通过 secilc/checkpolicy 校验后再按 Enforcing 切换 diff 调整 bootconfig/prop",
		},
		Confidence: ConfidenceVerified,
		Source:     "SELinux Enforcing 实机闭环记录",
		Keywords:   []string{"SELinux", "Enforcing", "Permissive", "avc", "camera", "相机", "plat_sepolicy.cil"},
	},
	{
		ID:      "kb-vendor-boot-overflow",
		Symptom: "vendor_boot 替换驱动或 ramdisk 后刷入报错 partition size exceeded",
		Area:    "boot/vendor_boot",
		Checks: []CheckItem{
			{Kind: "path", Value: "vendor_boot/bootconfig.txt"},
			{Kind: "cmd", Value: "fastboot getvar partition-size:vendor_boot_a"},
		},
		Fixes: []string{
			"回打包前运行 vendor_boot 空间预算检查，确认各 ramdisk 分片（platform/recovery/dlkm）总大小未超过分区上限",
		},
		Confidence: ConfidenceVerified,
		Source:     "vendor_boot v3/v4 分区预算排障",
		Keywords:   []string{"vendor_boot", "ramdisk", "dlkm", "预算", "超限", "overflow"},
	},
	{
		ID:      "kb-gms-play-integrity",
		Symptom: "改机型指纹后部分应用检测异常（Play Integrity / 密钥证明）",
		Area:    "prop/security",
		Checks: []CheckItem{
			{Kind: "prop", Value: "ro.build.fingerprint"},
			{Kind: "prop", Value: "ro.build.version.security_patch"},
			{Kind: "prop", Value: "ro.product.first_api_level"},
		},
		Fixes: []string{
			"通过 Prop 覆盖链检查各分区 ro.build.fingerprint 与 ro.build.version.security_patch 是否一致；硬件级 attestation 不可仅靠 prop 绕过",
		},
		Confidence: ConfidenceDubious,
		Source:     "社区经验（受 Google 服务端策略变动影响，存疑）",
		Keywords:   []string{"fingerprint", "Play Integrity", "safetynet", "security_patch", "first_api_level"},
	},
}

// RenderEntryMarkdown formats one entry as compact, copyable Markdown without tutorial prose.
func RenderEntryMarkdown(e Entry) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("### %s\n", e.Symptom))
	sb.WriteString(fmt.Sprintf("- 领域：`%s` · 置信度：`%s` · 来源：%s\n", e.Area, e.Confidence, e.Source))
	if len(e.Checks) > 0 {
		sb.WriteString("- 检查项：\n")
		for _, c := range e.Checks {
			sb.WriteString(fmt.Sprintf("  - [%s] `%s`\n", c.Kind, c.Value))
		}
	}
	if len(e.Fixes) > 0 {
		sb.WriteString("- 排查与修改点：\n")
		for _, f := range e.Fixes {
			sb.WriteString(fmt.Sprintf("  - %s\n", f))
		}
	}
	return sb.String()
}

// All returns a deep copy of all read-only knowledge base entries with pre-rendered Markdown.
func All() []Entry {
	out := make([]Entry, len(builtinEntries))
	for i, e := range builtinEntries {
		e.Checks = slices.Clone(e.Checks)
		e.Fixes = slices.Clone(e.Fixes)
		e.Keywords = slices.Clone(e.Keywords)
		e.Markdown = RenderEntryMarkdown(e)
		out[i] = e
	}
	return out
}

// Search matches query tokens (case-insensitive) against prop keys, filenames, path fragments,
// partition names, log keywords, area, and bilingual symptom text (REQ-06).
func Search(query string) SearchResult {
	q := strings.TrimSpace(query)
	all := All()
	if q == "" {
		return SearchResult{
			Query:      "",
			TotalCount: len(all),
			Items:      all,
		}
	}
	tokens := strings.Fields(strings.ToLower(q))
	matched := make([]Entry, 0, len(all))
	for _, e := range all {
		var hay strings.Builder
		hay.WriteString(strings.ToLower(e.ID + " " + e.Symptom + " " + e.Area + " " + e.Confidence + " " + e.Source))
		for _, kw := range e.Keywords {
			hay.WriteString(" " + strings.ToLower(kw))
		}
		for _, c := range e.Checks {
			hay.WriteString(" " + strings.ToLower(c.Kind+" "+c.Value))
		}
		for _, f := range e.Fixes {
			hay.WriteString(" " + strings.ToLower(f))
		}
		full := hay.String()
		ok := true
		for _, tok := range tokens {
			if !strings.Contains(full, tok) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, e)
		}
	}
	return SearchResult{
		Query:      q,
		TotalCount: len(matched),
		Items:      matched,
	}
}
