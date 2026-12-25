package debloat

import (
	"path"
	"slices"
	"strings"
)

// PackageKnowledge describes one curated Android package entry in the offline encyclopedia,
// inspired by Universal Android Debloater Next Generation (UAD-ng) and HyperOS/MIUI debloat lists.
type PackageKnowledge struct {
	PackageName     string   `json:"packageName"`
	DisplayName     string   `json:"displayName"`
	Ecosystem       string   `json:"ecosystem"`       // "MIUI/HyperOS" | "OPPO/ColorOS" | "Samsung" | "Google" | "AOSP" | "Carrier"
	RemovalSafety   string   `json:"removalSafety"`   // "recommended" | "advanced" | "expert" | "unsafe"
	DescriptionZh   string   `json:"descriptionZh"`
	ImpactWarningZh string   `json:"impactWarningZh,omitempty"`
	Dependencies    []string `json:"dependencies,omitempty"`
}

// DeviceInstalledPkg represents a read-only installed package record retrieved from a connected device.
type DeviceInstalledPkg struct {
	PackageName string `json:"packageName"`
	APKPath     string `json:"apkPath"`
	IsSystem    bool   `json:"isSystem"`
}

// DevicePackageAuditItem combines one device package with offline encyclopedia intelligence
// and an optional safe Magisk / KernelSU / APatch systemless REPLACE directory suggestion.
type DevicePackageAuditItem struct {
	PackageName          string   `json:"packageName"`
	APKPath              string   `json:"apkPath"`
	IsSystem             bool     `json:"isSystem"`
	Known                bool     `json:"known"`
	DisplayName          string   `json:"displayName,omitempty"`
	Ecosystem            string   `json:"ecosystem,omitempty"`
	RemovalSafety        string   `json:"removalSafety"` // "recommended" | "advanced" | "expert" | "unsafe" | "unknown"
	DescriptionZh        string   `json:"descriptionZh,omitempty"`
	ImpactWarningZh      string   `json:"impactWarningZh,omitempty"`
	Dependencies         []string `json:"dependencies,omitempty"`
	SuggestedReplacePath string   `json:"suggestedReplacePath,omitempty"`
}

// DevicePackageAuditReport summarizes a read-only audit of packages installed on a connected device.
type DevicePackageAuditReport struct {
	TotalCount       int                      `json:"totalCount"`
	SystemCount      int                      `json:"systemCount"`
	UserCount        int                      `json:"userCount"`
	KnownCount       int                      `json:"knownCount"`
	RecommendedCount int                      `json:"recommendedCount"`
	AdvancedCount    int                      `json:"advancedCount"`
	ExpertCount      int                      `json:"expertCount"`
	UnsafeCount      int                      `json:"unsafeCount"`
	UnknownCount     int                      `json:"unknownCount"`
	Items            []DevicePackageAuditItem `json:"items"`
}

const (
	SafetyRecommended = "recommended"
	SafetyAdvanced    = "advanced"
	SafetyExpert      = "expert"
	SafetyUnsafe      = "unsafe"
	SafetyUnknown     = "unknown"
)

var builtinPackageKnowledgeList = []PackageKnowledge{
	// ======================== MIUI / HyperOS ========================
	{
		PackageName:   "com.miui.msa.global",
		DisplayName:   "MIUI 国际版系统广告服务 (MSA)",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "MIUI/HyperOS 国际版系统级广告投放与推荐组件，精简后可显著减少系统广告与后台唤醒。",
	},
	{
		PackageName:   "com.miui.systemAdSolution",
		DisplayName:   "小米系统广告解决方案 (MSA)",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "国行 MIUI/HyperOS 系统内置广告服务框架，负责开屏与信息流广告投放，可安全精简。",
	},
	{
		PackageName:   "com.miui.analytics",
		DisplayName:   "小米数据分析与遥测",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "后台收集设备使用习惯、广告点击与系统统计数据并上报服务器，可安全精简。",
	},
	{
		PackageName:   "com.miui.daemon",
		DisplayName:   "MIUI 后台统计守护进程",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "常驻后台收集性能遥测与诊断日志的守护服务，精简有助于降低后台耗电。",
	},
	{
		PackageName:   "com.miui.hybrid",
		DisplayName:   "快应用服务框架",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "免安装快应用运行环境，常被广告或网页自动拉起，精简后可杜绝误触跳转快应用。",
	},
	{
		PackageName:   "com.miui.hybrid.accessory",
		DisplayName:   "快应用辅助扩展",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "快应用框架的配套扩展组件，与快应用服务框架一并精简即可。",
		Dependencies:  []string{"com.miui.hybrid"},
	},
	{
		PackageName:   "com.miui.browser",
		DisplayName:   "小米浏览器",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "MIUI/HyperOS 内置浏览器，含较多资讯推送与广告，安装第三方浏览器后可安全精简。",
	},
	{
		PackageName:   "com.android.browser",
		DisplayName:   "系统默认浏览器",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "MIUI 沿用 AOSP 包名的系统内置浏览器，安装 Chrome/Edge/Via 等替代品后可安全精简。",
	},
	{
		PackageName:   "com.xiaomi.gamecenter",
		DisplayName:   "小米游戏中心",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "小米渠道游戏商店与社区推广客户端，不玩小米渠道服游戏时可安全精简。",
	},
	{
		PackageName:   "com.xiaomi.gamecenter.sdk.service",
		DisplayName:   "小米游戏服务框架",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "为小米渠道服游戏提供账号登录与内购 SDK 支持，不使用小米渠道服可安全精简。",
		Dependencies:  []string{"com.xiaomi.gamecenter"},
	},
	{
		PackageName:   "com.xiaomi.mipicks",
		DisplayName:   "GetApps (小米海外应用商店)",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "国际版预装的小米应用商店，经常后台静默推送应用更新与推荐，可安全精简。",
	},
	{
		PackageName:     "com.xiaomi.market",
		DisplayName:     "小米应用商店",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "国行小米应用商店，同时承担部分系统组件更新分发。",
		ImpactWarningZh: "精简后将无法通过内置商店更新系统预装组件，请确保已有替代应用商店。",
	},
	{
		PackageName:   "com.xiaomi.shop",
		DisplayName:   "小米商城",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "小米官方电商购物预装应用，完全独立，可安全精简。",
	},
	{
		PackageName:   "com.miui.video",
		DisplayName:   "小米视频",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "系统内置在线视频客户端，含信息流推荐，使用第三方播放器后可安全精简。",
	},
	{
		PackageName:   "com.miui.videoplayer",
		DisplayName:   "小米视频 (国际版)",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "国际版系统内置视频播放器，可使用 MX Player/VLC 等替代后安全精简。",
	},
	{
		PackageName:   "com.miui.player",
		DisplayName:   "小米音乐",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "系统内置音乐播放器与在线曲库，使用第三方音乐应用后可安全精简。",
	},
	{
		PackageName:     "com.miui.yellowpage",
		DisplayName:     "小米生活黄页",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyRecommended,
		DescriptionZh:   "提供来电企业名称识别、骚扰号码标记及生活服务入口。",
		ImpactWarningZh: "精简后拨号界面不再显示商户黄页名称与部分骚扰拦截云端标记。",
	},
	{
		PackageName:   "com.miui.bugreport",
		DisplayName:   "用户反馈与错误报告",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "用于向小米提交系统 Bug 报告与崩溃日志的客户端，日常使用可安全精简。",
	},
	{
		PackageName:   "com.miui.miservice",
		DisplayName:   "小米服务与反馈",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "小米售后支持、常见问题与反馈入口应用，可安全精简。",
	},
	{
		PackageName:     "com.miui.voiceassist",
		DisplayName:     "小爱同学",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "小米语音助手客户端，支持语音唤醒、智能家居控制与识屏功能。",
		ImpactWarningZh: "精简后语音唤醒、长按电源键呼出小爱及部分识屏快捷入口将失效。",
	},
	{
		PackageName:     "com.xiaomi.aiasst.service",
		DisplayName:     "小爱通话 / AI 助理服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "提供 AI 自动接听、通话实时字幕与语音转文字能力。",
		ImpactWarningZh: "精简后 AI 通话防骚扰与通话字幕功能将不可用。",
	},
	{
		PackageName:     "com.miui.personalassistant",
		DisplayName:     "智能助理 (负一屏)",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "桌面最左侧负一屏信息聚合卡片、快递提醒与快捷入口。",
		ImpactWarningZh: "精简后桌面负一屏及相关桌面小部件将无法使用。",
	},
	{
		PackageName:   "com.miui.touchassistant",
		DisplayName:   "悬浮球",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "屏幕边缘快捷操作悬浮球工具，不使用悬浮球时可安全精简。",
	},
	{
		PackageName:   "com.miui.contentextension",
		DisplayName:   "传送门",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "长按屏幕文字/图片进行分词、识图与快捷搜索的辅助组件，不用可安全精简。",
	},
	{
		PackageName:     "com.xiaomi.joyose",
		DisplayName:     "Joyose 云控与游戏温控服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "小米云端策略下发组件，负责游戏性能/温控调度及部分营销短信解析。",
		ImpactWarningZh: "精简会解除云控温控限制，可能引起游戏发热加剧或偶发系统设置项异常。",
	},
	{
		PackageName:     "com.miui.powerkeeper",
		DisplayName:     "电量与性能",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "控制 MIUI/HyperOS 后台省电策略、高刷动态切换及应用冻结的核心服务。",
		ImpactWarningZh: "高风险！部分 HyperOS 版本删除后会导致屏幕锁定 60Hz、后台耗电激增甚至卡开机。",
	},
	{
		PackageName:     "com.miui.securitycenter",
		DisplayName:     "小米手机管家 (安全中心)",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "MIUI/HyperOS 权限管理、自启动、省电、应用锁与安全校验的核心系统组件。",
		ImpactWarningZh: "绝对禁止删除！删除必然导致系统无法启动 (Bootloop) 或系统核心功能全面崩溃。",
	},
	{
		PackageName:     "com.miui.guardprovider",
		DisplayName:     "安全守护与病毒扫描引擎",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "手机管家内置的安全扫描与安装拦截底层组件。",
		ImpactWarningZh: "与手机管家紧耦合，部分固件精简会导致应用安装校验异常或手机管家闪退。",
		Dependencies:    []string{"com.miui.securitycenter"},
	},
	{
		PackageName:     "com.miui.home",
		DisplayName:     "小米系统桌面",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "MIUI/HyperOS 默认系统桌面、最近任务多任务界面与全面屏手势核心宿主。",
		ImpactWarningZh: "严禁直接删除！无替代桌面时删除会导致开机无桌面、手势失效与多任务不可用。",
	},
	{
		PackageName:     "com.miui.cloudservice",
		DisplayName:     "小米云服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "同步联系人、相册、短信、备忘录并与小米账号及查找手机关联。",
		ImpactWarningZh: "已登录小米账号且开启查找设备时强行删除可能触发系统异常或重启循环，建议先退出账号。",
		Dependencies:    []string{"com.xiaomi.account", "com.xiaomi.finddevice"},
	},
	{
		PackageName:     "com.miui.cloudbackup",
		DisplayName:     "小米云备份",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "桌面布局、系统设置与应用数据的云端整机备份服务。",
		ImpactWarningZh: "精简后无法使用小米云端整机备份与恢复。",
	},
	{
		PackageName:     "com.miui.gallery",
		DisplayName:     "小米相册",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "系统默认相册应用，负责照片浏览、编辑及相机左下角缩略图跳转。",
		ImpactWarningZh: "精简后小米相机左下角点击相册预览可能无法正常跳转查看照片。",
	},
	{
		PackageName:   "com.miui.notes",
		DisplayName:   "小米笔记",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置笔记与待办应用，不使用时可安全精简。",
	},
	{
		PackageName:   "com.miui.weather2",
		DisplayName:   "小米天气",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置天气预报应用，不使用系统天气插件时可安全精简。",
	},
	{
		PackageName:   "com.miui.compass",
		DisplayName:   "指南针",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置电子罗盘与水平仪工具，可安全精简。",
	},
	{
		PackageName:   "com.miui.calculator",
		DisplayName:   "小米计算器",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置计算器与汇率换算工具，可随时用第三方计算器替代。",
	},
	{
		PackageName:   "com.miui.fm",
		DisplayName:   "收音机",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "有线耳机 FM 调频收音机客户端，可安全精简。",
	},
	{
		PackageName:     "com.miui.cleanmaster",
		DisplayName:     "小米垃圾清理",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyRecommended,
		DescriptionZh:   "手机管家调用的缓存垃圾扫描清理模块，含较多广告推荐。",
		ImpactWarningZh: "精简后手机管家中的“垃圾清理”入口将不可用，不影响其余系统功能。",
	},
	{
		PackageName:   "com.xiaomi.payment",
		DisplayName:   "米币支付",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "小米主题商店、阅读与游戏渠道服的米币充值结算组件，可安全精简。",
	},
	{
		PackageName:     "com.mipay.wallet",
		DisplayName:     "小米钱包",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "NFC 公交卡、门禁卡、车钥匙及银行卡 Mi Pay 管理客户端。",
		ImpactWarningZh: "精简后将无法使用 NFC 门禁卡、交通卡与车钥匙功能。",
		Dependencies:    []string{"com.miui.tsmclient"},
	},
	{
		PackageName:     "com.miui.tsmclient",
		DisplayName:     "小米智能卡底层服务 (TSM)",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "NFC 安全芯片 (eSE) 交通卡、门禁卡读写与模拟的底层服务。",
		ImpactWarningZh: "精简后小米钱包 NFC 刷卡功能完全失效。",
	},
	{
		PackageName:     "com.xiaomi.mirror",
		DisplayName:     "小米妙享 / 跨屏协同",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "与小米平板、电脑进行屏幕镜像、剪贴板共享及文件拖拽互联的服务。",
		ImpactWarningZh: "精简后澎湃智联/小米妙享跨设备协同功能将不可用。",
	},
	{
		PackageName:     "com.milink.service",
		DisplayName:     "米联投屏与互联服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "无线投屏、音频流转及小米生态设备发现的底层互联服务。",
		ImpactWarningZh: "精简后系统自带无线投屏与多设备互联流转将失效。",
	},
	{
		PackageName:     "com.xiaomi.account",
		DisplayName:     "小米账号核心服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "MIUI/HyperOS 系统账号认证、主题授权及解锁绑定核心组件。",
		ImpactWarningZh: "绝对高危！删除极易导致开机卡死、系统设置崩溃或无法通过设备激活校验。",
	},
	{
		PackageName:     "com.xiaomi.finddevice",
		DisplayName:     "查找设备 (FindDevice)",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "小米防盗锁机与云端定位校验服务，深度集成在系统启动链路中。",
		ImpactWarningZh: "绝对禁止删除！MIUI/HyperOS 开机强校验该组件，删除必然卡米/Bootloop。",
	},
	{
		PackageName:     "com.xiaomi.simactivate.service",
		DisplayName:     "小米 SIM 卡激活服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "通过发送国际/校验短信激活小米免费网络短信与云同步号码绑定。",
		ImpactWarningZh: "精简后可避免换卡时弹窗提示激活 SIM 卡，但免费网络短信与部分云端短信同步将不可用。",
	},
	{
		PackageName:     "com.miui.core",
		DisplayName:     "MIUI/HyperOS 框架核心",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "所有小米系统应用共同依赖的底层运行时与 SDK 库。",
		ImpactWarningZh: "绝对禁止删除！删除必然导致系统无法启动。",
	},
	{
		PackageName:     "com.miui.rom",
		DisplayName:     "MIUI/HyperOS 系统核心资源",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "提供系统级主题资源、框架布局与基础配置的核心包。",
		ImpactWarningZh: "绝对禁止删除！删除必然导致系统无法启动。",
	},
	{
		PackageName:     "com.miui.miwallpaper",
		DisplayName:     "小米壁纸服务",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "管理桌面与锁屏静态/动态壁纸渲染及超级壁纸。",
		ImpactWarningZh: "精简可能导致无法更换系统壁纸或锁屏显示黑屏。",
	},
	{
		PackageName:   "com.xiaomi.midrop",
		DisplayName:   "小米互传 (ShareMe)",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "局域网高速点对点文件互传客户端，不用时可安全精简。",
	},
	{
		PackageName:   "com.xiaomi.scanner",
		DisplayName:   "扫一扫",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "二维码扫描、文档拍照识字与名片识别工具，可安全精简。",
	},
	{
		PackageName:   "com.miui.screenrecorder",
		DisplayName:   "屏幕录制",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置录屏应用，可使用第三方录屏工具替代。",
	},
	{
		PackageName:   "com.miui.huanji",
		DisplayName:   "小米换机",
		Ecosystem:     "MIUI/HyperOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "新旧手机数据迁移助手，完成换机后可安全精简。",
	},
	{
		PackageName:     "com.miui.freeform",
		DisplayName:     "自由窗口 / 小窗模式",
		Ecosystem:       "MIUI/HyperOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "MIUI/HyperOS 浮窗与小窗多任务窗口管理服务。",
		ImpactWarningZh: "精简后小窗功能失效，部分 HyperOS 固件可能引发通知下拉小窗异常。",
	},

	// ======================== OPPO / ColorOS / OnePlus ========================
	{
		PackageName:   "com.heytap.browser",
		DisplayName:   "欢太浏览器 (OPPO 浏览器)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh: "ColorOS 内置浏览器，含新闻推送与广告流，安装第三方浏览器后可安全精简。",
	},
	{
		PackageName:     "com.heytap.market",
		DisplayName:     "OPPO 软件商店",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyRecommended,
		DescriptionZh:   "欢太官方应用市场，日常安装第三方商店后可精简。",
		ImpactWarningZh: "精简后系统预装应用更新需通过其他渠道获取。",
	},
	{
		PackageName:   "com.heytap.music",
		DisplayName:   "OPPO 音乐",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "ColorOS 内置在线音乐播放器，使用第三方音乐 App 后可安全精简。",
	},
	{
		PackageName:   "com.heytap.yoli",
		DisplayName:   "OPPO 视频",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "ColorOS 内置在线视频客户端，可安全精简。",
	},
	{
		PackageName:   "com.heytap.pictorial",
		DisplayName:   "乐划锁屏 (锁屏杂志)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "锁屏界面轮播资讯与推广壁纸服务，精简可减少锁屏流量消耗与广告。",
	},
	{
		PackageName:     "com.heytap.cloud",
		DisplayName:     "欢太云服务",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "OPPO/一加/真我云端相册、联系人与整机备份同步服务。",
		ImpactWarningZh: "精简后无法使用欢太云同步与云端查找备份功能。",
	},
	{
		PackageName:   "com.heytap.speechassist",
		DisplayName:   "小布助手 (Breeno 语音)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "ColorOS 语音助手客户端，不使用语音唤醒时可安全精简。",
	},
	{
		PackageName:   "com.coloros.gamespace",
		DisplayName:   "ColorOS 游戏空间",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "游戏收纳盒与游戏浮窗侧边栏工具，不依赖游戏助手时可精简。",
	},
	{
		PackageName:   "com.coloros.assistantscreen",
		DisplayName:   "速览 (负一屏)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "ColorOS 桌面负一屏智能卡片与资讯聚合服务，可安全精简。",
	},
	{
		PackageName:   "com.coloros.weather2",
		DisplayName:   "ColorOS 天气",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "系统内置天气预报客户端，可安全精简。",
	},
	{
		PackageName:     "com.coloros.phonemanager",
		DisplayName:     "ColorOS 手机管家",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "管理清理加速、权限审查、骚扰拦截与支付保护的系统安全应用。",
		ImpactWarningZh: "与系统安全策略集成较深，精简可能导致部分设置入口闪退。",
	},
	{
		PackageName:   "com.oplus.crashbox",
		DisplayName:   "Oplus 崩溃日志收集器",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "后台捕获应用崩溃堆栈并上传诊断数据的服务，可安全精简。",
	},
	{
		PackageName:   "com.oplus.statistics.rom",
		DisplayName:   "ColorOS 系统数据统计",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "ColorOS 用户体验改进计划与使用行为遥测上报组件，可安全精简。",
	},
	{
		PackageName:   "com.oplus.ocar",
		DisplayName:   "OPPO Car+ 车联",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "手机与车载屏幕投屏互联客户端，不使用车联时可安全精简。",
	},
	{
		PackageName:     "com.oplus.cosa",
		DisplayName:     "ColorOS 应用增强服务 (COSA)",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "面向游戏与应用的性能增强、帧率插帧及云控调度接口服务。",
		ImpactWarningZh: "精简后部分游戏超帧/稳帧特性及游戏助手联动可能失效。",
	},
	{
		PackageName:     "com.oplus.apprecover",
		DisplayName:     "系统应用找回",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "允许用户恢复被卸载的 ColorOS 预装应用的系统组件。",
		ImpactWarningZh: "精简后设置中的“系统可卸载应用找回”功能将不可用。",
	},
	{
		PackageName:     "com.oplus.deepthinker",
		DisplayName:     "ColorOS 智慧引擎 (DeepThinker)",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "在本地学习用户作息习惯以驱动智慧建议、应用预加载与智能省电。",
		ImpactWarningZh: "精简后基于场景预测的负一屏建议与智能提醒将失效。",
	},
	{
		PackageName:     "com.oplus.battery",
		DisplayName:     "Oplus 电池与能耗管理",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "负责 ColorOS 电量统计、超级省电、后台冻结与充电保护。",
		ImpactWarningZh: "高风险！精简会导致设置中“电池”页面闪退并失去后台温控与省电控制。",
	},
	{
		PackageName:   "com.nearme.gamecenter",
		DisplayName:   "OPPO 游戏中心 (NearMe)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "欢太渠道游戏分发平台与推广组件，可安全精简。",
	},
	{
		PackageName:   "com.nearme.statistics.rom",
		DisplayName:   "NearMe 系统遥测统计",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "旧版欢太系统遥测统计上报服务，可安全精简。",
	},
	{
		PackageName:     "com.finshell.wallet",
		DisplayName:     "欢太钱包 / OPPO Pay",
		Ecosystem:       "OPPO/ColorOS",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "管理 NFC 交通卡、门禁卡、车钥匙及金融服务的钱包客户端。",
		ImpactWarningZh: "精简后无法使用 NFC 门禁/公交卡刷卡功能。",
	},
	{
		PackageName:   "com.redteamobile.roaming",
		DisplayName:   "国际上网 (红茶移动)",
		Ecosystem:     "OPPO/ColorOS",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "内置境外虚拟 SIM 漫游流量购买服务，无需出境漫游套餐时可安全精简。",
	},

	// ======================== Samsung / One UI ========================
	{
		PackageName:   "com.samsung.android.bixby.agent",
		DisplayName:   "Bixby 语音助手",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星内置智能语音助手主程序，不使用 Bixby 时可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.bixby.wakeup",
		DisplayName:   "Bixby 语音唤醒",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "后台持续监听“Hi Bixby”唤醒词的语音触发组件，精简可省电。",
		Dependencies:  []string{"com.samsung.android.bixby.agent"},
	},
	{
		PackageName:   "com.samsung.android.app.spage",
		DisplayName:   "Samsung Free (负一屏)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星 One UI 桌面最左侧新闻资讯与播客聚合页面，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.game.gamehome",
		DisplayName:   "三星游戏中心 (Gaming Hub)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星游戏启动器与推荐中心，不用时可安全精简。",
	},
	{
		PackageName:     "com.samsung.android.game.gos",
		DisplayName:     "Game Optimizing Service (GOS)",
		Ecosystem:       "Samsung",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "三星游戏性能与温控动态调频服务，常被玩家精简以解除游戏帧率/分辨率限制。",
		ImpactWarningZh: "精简后高负载游戏发热和功耗可能上升，且三星游戏插件依赖该组件。",
	},
	{
		PackageName:   "com.samsung.android.arzone",
		DisplayName:   "三星 AR 专区",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "相机 AR 涂鸦、贴纸与趣味滤镜入口应用，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.aremoji",
		DisplayName:   "三星动态萌拍 (AR Emoji)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "3D 虚拟形象表情包生成组件，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.app.tips",
		DisplayName:   "三星使用技巧",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "One UI 新手引导与功能介绍手册，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.mdx",
		DisplayName:   "连接至 Windows 服务 (MDX)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星与 Windows“手机连接”跨屏同步服务，不使用该功能时可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.rubin.app",
		DisplayName:   "三星自定义服务 (Customization Service)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "分析用户位置、应用使用与浏览习惯以提供个性化推荐的后台服务，可安全精简。",
	},
	{
		PackageName:   "com.sec.android.app.sbrowser",
		DisplayName:   "三星浏览器",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星内置浏览器，安装其他浏览器后可安全精简。",
	},
	{
		PackageName:     "com.sec.android.app.samsungapps",
		DisplayName:     "三星应用商店 (Galaxy Store)",
		Ecosystem:       "Samsung",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "三星官方应用商店，负责 Good Lock 与三星原生应用更新。",
		ImpactWarningZh: "精简后无法在线更新三星系统组件与 Good Lock 插件。",
	},
	{
		PackageName:     "com.sec.android.app.launcher",
		DisplayName:     "One UI 主屏幕",
		Ecosystem:       "Samsung",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "三星默认系统桌面、手势导航与多任务切换视图宿主。",
		ImpactWarningZh: "严禁直接删除！删除会导致无法显示桌面及最近任务异常。",
	},
	{
		PackageName:   "com.facebook.katana",
		DisplayName:   "Facebook 预装客户端",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "厂商预装的 Facebook 主客户端，可安全精简。",
	},
	{
		PackageName:   "com.facebook.system",
		DisplayName:   "Facebook App Installer",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "预装在系统分区的 Facebook 静默安装器，强烈建议精简。",
	},
	{
		PackageName:   "com.facebook.appmanager",
		DisplayName:   "Facebook App Manager",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "预装在系统分区的 Facebook 后台自动更新组件，强烈建议精简。",
	},
	{
		PackageName:   "com.facebook.services",
		DisplayName:   "Facebook Services",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Facebook 后台常驻辅助与推送服务，强烈建议精简。",
	},
	{
		PackageName:   "com.microsoft.skydrive",
		DisplayName:   "Microsoft OneDrive",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "与三星相册深度绑定的微软云盘预装客户端，不用时可安全精简。",
	},
	{
		PackageName:   "com.microsoft.office.officehubrow",
		DisplayName:   "Microsoft 365 (Office)",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "厂商预装的微软 Office 办公套件客户端，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.knox.analytics.uploader",
		DisplayName:   "Knox 分析数据上报器",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "向三星上传 Knox 安全分析遥测数据的后台组件，可安全精简。",
	},
	{
		PackageName:   "com.samsung.android.oneconnect",
		DisplayName:   "SmartThings 智能家居",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "三星物联网家电与蓝牙设备控制中心，不使用三星生态设备时可精简。",
	},
	{
		PackageName:   "com.samsung.android.smartswitchassistant",
		DisplayName:   "三星 S 换机助手组件",
		Ecosystem:     "Samsung",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "开机向导数据迁移辅助组件，完成换机后可安全精简。",
	},

	// ======================== Google / GMS ========================
	{
		PackageName:   "com.google.android.youtube",
		DisplayName:   "YouTube",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 预装视频客户端，可随时从商店重装或精简。",
	},
	{
		PackageName:   "com.google.android.apps.youtube.music",
		DisplayName:   "YouTube Music",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 流媒体音乐客户端，不使用时可安全精简。",
	},
	{
		PackageName:   "com.google.android.videos",
		DisplayName:   "Google TV (Play 影视)",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 影视点播与剧集订阅应用，可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.tachyon",
		DisplayName:   "Google Meet (原 Duo)",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 视频通话与在线会议预装应用，可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.magazines",
		DisplayName:   "Google 新闻",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 新闻资讯聚合阅读客户端，可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.books",
		DisplayName:   "Google Play 图书",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "电子书与有声书阅读器，可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.podcasts",
		DisplayName:   "Google 播客",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 播客客户端（已停止维护），可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.wellbeing",
		DisplayName:   "数字健康与家长控制",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "统计每日屏幕使用时长与应用限时提醒，精简可减少后台统计开销。",
	},
	{
		PackageName:   "com.google.android.feedback",
		DisplayName:   "Google 崩溃反馈代理",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "应用崩溃时向 Google Play 上报诊断信息的反馈代理，可安全精简。",
	},
	{
		PackageName:   "com.google.android.marvin.talkback",
		DisplayName:   "Android 无障碍套件 (TalkBack)",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "面向视障用户的屏幕语音朗读与无障碍操作辅助组件，不需要时可安全精简。",
	},
	{
		PackageName:     "com.google.android.googlequicksearchbox",
		DisplayName:     "Google 搜索与语音助理",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "Google 搜索框、Google Assistant、Discover 资讯流及圈选即搜载体。",
		ImpactWarningZh: "精简后 Google 语音助理、桌面搜索栏与以图搜图功能将不可用。",
	},
	{
		PackageName:     "com.google.android.gms",
		DisplayName:     "Google Play 服务 (GMS)",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "Google 生态核心基础服务层（FCM 推送、定位、安全验证、账号认证与地图 SDK）。",
		ImpactWarningZh: "高风险！精简会导致 Play 商店、海外应用 FCM 推送、银行/游戏安全校验大面积失效。",
		Dependencies:    []string{"com.google.android.gsf", "com.android.vending"},
	},
	{
		PackageName:     "com.google.android.gsf",
		DisplayName:     "Google 服务框架 (GSF)",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "GMS 底层账号与设备 ID 注册框架。",
		ImpactWarningZh: "高风险！与 GMS 强绑定，删除会导致所有依赖 Google 服务的软件闪退。",
		Dependencies:    []string{"com.google.android.gms"},
	},
	{
		PackageName:     "com.android.vending",
		DisplayName:     "Google Play 商店",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "Google 官方应用分发市场、应用内购校验与 Play Protect 安全验证。",
		ImpactWarningZh: "精简后无法使用 Play 商店下载更新应用，且部分付费应用授权验证会失败。",
		Dependencies:    []string{"com.google.android.gms"},
	},
	{
		PackageName:   "com.google.android.apps.maps",
		DisplayName:   "Google 地图",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "预装地图与导航客户端，不用时可安全精简。",
	},
	{
		PackageName:   "com.google.android.gm",
		DisplayName:   "Gmail 邮箱",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 电子邮件客户端，可安全精简。",
	},
	{
		PackageName:   "com.google.android.apps.photos",
		DisplayName:   "Google 相册",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 云端照片管理客户端（非 Pixel 机型有原生相册时可安全精简）。",
	},
	{
		PackageName:   "com.android.chrome",
		DisplayName:   "Google Chrome 浏览器",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "预装 Chrome 浏览器（Android 10+ 已独立于 System WebView，安装其他浏览器后可安全精简）。",
	},
	{
		PackageName:     "com.google.android.as",
		DisplayName:     "Android System Intelligence",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "提供实时字幕、智能剪贴板回复、听歌识曲与屏幕防熄屏注视检测。",
		ImpactWarningZh: "精简后实时字幕 (Live Caption) 与智能复制建议等 AI 辅助特性将不可用。",
	},
	{
		PackageName:   "com.google.android.apps.turbo",
		DisplayName:   "Device Health Services",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "根据使用习惯估算剩余电池续航时间并驱动自适应亮度学习，精简不影响正常充电与续航。",
	},
	{
		PackageName:   "com.google.android.apps.docs",
		DisplayName:   "Google 云端硬盘 (Drive)",
		Ecosystem:     "Google",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Google 网盘预装客户端，不使用时可安全精简。",
	},
	{
		PackageName:     "com.google.android.webview",
		DisplayName:     "Android System WebView",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "系统级内嵌网页渲染内核，绝大多数 App 的登录页和内嵌页面均依赖此组件。",
		ImpactWarningZh: "禁止删除！无替代 WebView 时删除会导致大量应用启动即闪退。",
	},
	{
		PackageName:     "com.google.android.permissioncontroller",
		DisplayName:     "Google 权限控制器",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "Android 运行时权限弹窗、角色管理与隐私仪表盘核心模块。",
		ImpactWarningZh: "绝对禁止删除！删除会导致系统崩溃或应用无法申请任何权限。",
	},
	{
		PackageName:     "com.google.android.packageinstaller",
		DisplayName:     "Google 软件包安装程序",
		Ecosystem:       "Google",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "负责本地 APK 安装与卸载界面的系统核心组件。",
		ImpactWarningZh: "禁止删除！删除后将无法通过系统界面安装或卸载任何应用。",
	},

	// ======================== AOSP / Core System ========================
	{
		PackageName:     "com.android.systemui",
		DisplayName:     "Android 系统界面 (SystemUI)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "状态栏、通知栏、锁屏界面、导航栏与音量面板的绝对核心进程。",
		ImpactWarningZh: "绝对禁止删除！删除必然导致黑屏、无法操作及卡开机。",
	},
	{
		PackageName:     "com.android.settings",
		DisplayName:     "系统设置 (Settings)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "Android 系统配置中心，管理网络、显示、权限、开发者选项等全部设置。",
		ImpactWarningZh: "绝对禁止删除！删除后将完全无法调整系统设置。",
	},
	{
		PackageName:     "com.android.phone",
		DisplayName:     "电话服务核心 (TeleService)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "蜂窝移动网络、基带通信、SIM 卡与语音通话核心进程。",
		ImpactWarningZh: "绝对禁止删除！删除会导致无信号、无法通话甚至触发系统反复重启。",
	},
	{
		PackageName:     "com.android.server.telecom",
		DisplayName:     "通话管理核心服务 (Telecom)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "调度来电、去电与通话音频路由的框架核心服务。",
		ImpactWarningZh: "绝对禁止删除！删除会导致通话功能彻底失效及系统异常。",
	},
	{
		PackageName:     "com.android.providers.telephony",
		DisplayName:     "电话与短信数据库提供器",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "存储 APN 接入点配置、短信彩信与通话记录的系统核心提供器。",
		ImpactWarningZh: "绝对禁止删除！删除会导致移动数据断网、无法收发短信及系统崩溃。",
	},
	{
		PackageName:     "com.android.providers.settings",
		DisplayName:     "系统设置存储提供器",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "持久化管理 system/secure/global 三大系统设置数据库的核心组件。",
		ImpactWarningZh: "绝对禁止删除！删除必然导致系统无法启动 (Bootloop)。",
	},
	{
		PackageName:     "com.android.providers.media",
		DisplayName:     "媒体存储提供器 (MediaProvider)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "负责全盘音视频/图片索引、分区存储 (Scoped Storage) 与铃声访问。",
		ImpactWarningZh: "绝对禁止删除！删除会导致相册空白、无法下载保存文件、铃声失效及应用崩溃。",
	},
	{
		PackageName:     "com.android.providers.media.module",
		DisplayName:     "媒体存储模块 (Mainline)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "Android 11+ 模块化媒体存储与分区存储访问核心。",
		ImpactWarningZh: "绝对禁止删除！删除会导致读写共享存储失败及大量应用闪退。",
	},
	{
		PackageName:     "com.android.permissioncontroller",
		DisplayName:     "AOSP 权限控制器",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "控制 Android 应用权限授予、撤销及默认应用角色分配的核心模块。",
		ImpactWarningZh: "绝对禁止删除！删除会导致系统启动异常或全部权限弹窗失效。",
	},
	{
		PackageName:     "com.android.packageinstaller",
		DisplayName:     "AOSP 软件包安装程序",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "处理 APK 安装与卸载确认流程的系统核心组件。",
		ImpactWarningZh: "禁止删除！删除后无法手动安装或卸载应用。",
	},
	{
		PackageName:     "com.android.webview",
		DisplayName:     "AOSP 系统 WebView",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "开源版 Android 系统内嵌浏览器内核。",
		ImpactWarningZh: "禁止删除！无其他 WebView 替代时删除会导致大量应用闪退。",
	},
	{
		PackageName:     "com.android.bluetooth",
		DisplayName:     "蓝牙协议栈核心服务",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyExpert,
		DescriptionZh:   "提供系统全部蓝牙音频、BLE 外设、车载与文件传输能力。",
		ImpactWarningZh: "高风险！精简后蓝牙完全不可用，且部分系统设置或音频服务可能报错。",
	},
	{
		PackageName:     "com.android.nfc",
		DisplayName:     "NFC 近场通信服务",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyAdvanced,
		DescriptionZh:   "驱动 NFC 芯片读取标签、门禁卡、交通卡与移动支付。",
		ImpactWarningZh: "精简后 NFC 功能完全不可用。",
	},
	{
		PackageName:   "com.android.egg",
		DisplayName:   "Android 版本彩蛋",
		Ecosystem:     "AOSP",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "设置中连续点击 Android 版本号触发的内置趣味小彩蛋，可安全精简。",
	},
	{
		PackageName:   "com.android.dreams.basic",
		DisplayName:   "基本屏幕保护程序",
		Ecosystem:     "AOSP",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "充电或底座模式下显示的基础屏保动画，可安全精简。",
	},
	{
		PackageName:     "com.android.printspooler",
		DisplayName:     "系统打印后台处理程序",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyRecommended,
		DescriptionZh:   "Android 无线打印队列与 PDF 打印输出支持。",
		ImpactWarningZh: "精简后无法使用系统无线打印及“打印为 PDF”功能。",
	},
	{
		PackageName:   "com.android.stk",
		DisplayName:   "SIM 卡工具包 (STK)",
		Ecosystem:     "AOSP",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "运营商 SIM 卡内置菜单工具，绝大多数用户无需使用，可安全精简。",
	},
	{
		PackageName:     "com.android.documentsui",
		DisplayName:     "系统文件选择器 (DocumentsUI)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "SAF (Storage Access Framework) 系统标准文件授权与选择界面。",
		ImpactWarningZh: "禁止删除！删除后所有第三方 App 均无法调用系统文件选择器或授权目录访问。",
	},
	{
		PackageName:     "com.android.externalstorage",
		DisplayName:     "外部存储提供器",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "管理内部存储与 SD 卡卷挂载及 SAF 访问的核心服务。",
		ImpactWarningZh: "绝对禁止删除！删除会导致应用无法读写内部存储空间。",
	},
	{
		PackageName:     "com.android.shell",
		DisplayName:     "ADB Shell 系统代理",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "USB 调试、ADB 命令执行与 BugReport 抓取的核心系统容器。",
		ImpactWarningZh: "绝对禁止删除！删除会导致 ADB 调试彻底瘫痪，出问题时无法通过 ADB 救砖。",
	},
	{
		PackageName:     "com.android.keychain",
		DisplayName:     "系统密钥链服务 (KeyChain)",
		Ecosystem:       "AOSP",
		RemovalSafety:   SafetyUnsafe,
		DescriptionZh:   "管理用户证书、VPN 凭据及企业 Wi-Fi 证书的核心组件。",
		ImpactWarningZh: "禁止删除！删除会导致 VPN、企业 Wi-Fi 与证书认证功能异常。",
	},

	// ======================== Carrier / Telemetry Bloat ========================
	{
		PackageName:   "com.qualcomm.qti.optinoverlay",
		DisplayName:   "高通遥测授权浮层",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "高通芯片平台附带的隐私遥测弹窗覆盖层，可安全精简。",
	},
	{
		PackageName:   "com.dti.att",
		DisplayName:   "AT&T 运营商应用推广器",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "运营商定制的后台推广软件自动下载安装服务，强烈建议精简。",
	},
	{
		PackageName:   "com.verizon.mips.services",
		DisplayName:   "Verizon 运营商后台服务",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "Verizon 定制设备推广与遥测组件，非对应运营商网络可安全精简。",
	},
	{
		PackageName:   "com.tmobile.pr.adapt",
		DisplayName:   "T-Mobile 运营商应用管理",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "T-Mobile 运营商自动推送预装软件服务，可安全精简。",
	},
	{
		PackageName:   "com.aura.oobe.carrier",
		DisplayName:   "IronSource 运营商开机推广",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "开机向导期间推送赞助第三方应用的广告框架，强烈建议精简。",
	},
	{
		PackageName:   "com.ironsrc.aura.tmo",
		DisplayName:   "IronSource 广告预装引擎",
		Ecosystem:     "Carrier",
		RemovalSafety: SafetyRecommended,
		DescriptionZh:   "静默下载推广应用的广告预装服务，强烈建议精简。",
	},
}

var packageKnowledgeIndex = func() map[string]PackageKnowledge {
	m := make(map[string]PackageKnowledge, len(builtinPackageKnowledgeList))
	for _, entry := range builtinPackageKnowledgeList {
		m[strings.ToLower(strings.TrimSpace(entry.PackageName))] = entry
	}
	return m
}()

// LookupPackageKnowledge looks up an Android package name (case-insensitively) in the offline encyclopedia.
func LookupPackageKnowledge(pkg string) (PackageKnowledge, bool) {
	key := strings.ToLower(strings.TrimSpace(pkg))
	if key == "" {
		return PackageKnowledge{}, false
	}
	entry, ok := packageKnowledgeIndex[key]
	if !ok {
		return PackageKnowledge{}, false
	}
	if len(entry.Dependencies) > 0 {
		deps := make([]string, len(entry.Dependencies))
		copy(deps, entry.Dependencies)
		entry.Dependencies = deps
	}
	return entry, true
}

// KnowledgeBaseCount returns the total number of curated Android packages in the offline encyclopedia.
func KnowledgeBaseCount() int {
	return len(packageKnowledgeIndex)
}

// ListAllPackageKnowledge returns a deterministic sorted copy of all encyclopedia entries.
func ListAllPackageKnowledge() []PackageKnowledge {
	out := make([]PackageKnowledge, 0, len(builtinPackageKnowledgeList))
	for _, entry := range builtinPackageKnowledgeList {
		cp := entry
		if len(entry.Dependencies) > 0 {
			cp.Dependencies = append([]string(nil), entry.Dependencies...)
		}
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b PackageKnowledge) int {
		return strings.Compare(a.PackageName, b.PackageName)
	})
	return out
}

// AuditDevicePackages analyzes a read-only installed package list from a connected device against
// the offline encyclopedia, summarizing safety tiers and computing safe Magisk/KernelSU/APatch
// systemless REPLACE directory suggestions for system packages.
func AuditDevicePackages(pkgs []DeviceInstalledPkg) DevicePackageAuditReport {
	report := DevicePackageAuditReport{
		Items: make([]DevicePackageAuditItem, 0, len(pkgs)),
	}
	seen := make(map[string]bool, len(pkgs))
	for _, p := range pkgs {
		pkgName := strings.TrimSpace(p.PackageName)
		if pkgName == "" {
			continue
		}
		lowKey := strings.ToLower(pkgName)
		if seen[lowKey] {
			continue
		}
		seen[lowKey] = true

		report.TotalCount++
		if p.IsSystem {
			report.SystemCount++
		} else {
			report.UserCount++
		}

		item := DevicePackageAuditItem{
			PackageName:   pkgName,
			APKPath:       strings.TrimSpace(p.APKPath),
			IsSystem:      p.IsSystem,
			RemovalSafety: SafetyUnknown,
		}
		if p.IsSystem {
			item.SuggestedReplacePath = suggestSystemlessReplacePath(item.APKPath)
		}

		if kb, ok := LookupPackageKnowledge(pkgName); ok {
			item.Known = true
			item.DisplayName = kb.DisplayName
			item.Ecosystem = kb.Ecosystem
			item.RemovalSafety = kb.RemovalSafety
			item.DescriptionZh = kb.DescriptionZh
			item.ImpactWarningZh = kb.ImpactWarningZh
			item.Dependencies = kb.Dependencies
			report.KnownCount++
		}

		switch item.RemovalSafety {
		case SafetyRecommended:
			report.RecommendedCount++
		case SafetyAdvanced:
			report.AdvancedCount++
		case SafetyExpert:
			report.ExpertCount++
		case SafetyUnsafe:
			report.UnsafeCount++
		default:
			item.RemovalSafety = SafetyUnknown
			report.UnknownCount++
		}

		report.Items = append(report.Items, item)
	}

	slices.SortFunc(report.Items, func(a, b DevicePackageAuditItem) int {
		ra, rb := safetySortRank(a.RemovalSafety), safetySortRank(b.RemovalSafety)
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a.PackageName, b.PackageName)
	})
	return report
}

func safetySortRank(safety string) int {
	switch safety {
	case SafetyRecommended:
		return 0
	case SafetyAdvanced:
		return 1
	case SafetyExpert:
		return 2
	case SafetyUnsafe:
		return 3
	default:
		return 4
	}
}

// suggestSystemlessReplacePath converts an on-device system APK path (e.g. /product/priv-app/MSA/MSA.apk)
// into a validated Magisk/KernelSU/APatch systemless REPLACE directory path (/system/product/priv-app/MSA).
// Returns "" for /data/app overlays, /apex mounts, or non-app/unsafe paths.
func suggestSystemlessReplacePath(apkPath string) string {
	p := strings.TrimSpace(apkPath)
	if !strings.HasPrefix(p, "/") || !strings.HasSuffix(strings.ToLower(p), ".apk") {
		return ""
	}
	dir := path.Clean(path.Dir(p))
	if dir == "/" || dir == "." {
		return ""
	}
	// Never suggest REPLACE for /data or /apex paths.
	if strings.HasPrefix(dir, "/data/") || strings.HasPrefix(dir, "/apex/") {
		return ""
	}
	// Only suggest directories inside recognized app containers (app / priv-app / data-app / overlay).
	if !strings.Contains(dir, "/app/") && !strings.Contains(dir, "/priv-app/") && !strings.Contains(dir, "/data-app/") {
		return ""
	}

	var candidate string
	switch {
	case strings.HasPrefix(dir, "/system/"):
		candidate = dir
	case strings.HasPrefix(dir, "/product/"),
		strings.HasPrefix(dir, "/system_ext/"),
		strings.HasPrefix(dir, "/vendor/"),
		strings.HasPrefix(dir, "/odm/"),
		strings.HasPrefix(dir, "/mi_ext/"):
		candidate = "/system" + dir
	default:
		return ""
	}
	if err := validateReplaceMountPath(candidate); err != nil {
		return ""
	}
	return candidate
}
