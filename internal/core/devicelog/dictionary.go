// Package devicelog implements strictly read-only ADB device discovery, panoramic device overview,
// streaming logcat capture, crash/boot-stage analysis, and the pure-offline 3-layer Android log
// English->Chinese translation engine.
//
// Zero GUI/Wails imports. Never issues any write/flash/push/reboot-to-flash command.
package devicelog

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	MatchSubstring = "substring"
	MatchRegex     = "regex"
	maxDictEntries = 5000
	maxDictBytes   = 4 << 20
)

// DictEntry represents one English->Chinese keyword translation entry.
type DictEntry struct {
	Keyword     string `json:"keyword"`
	Translation string `json:"translation"`
	Category    string `json:"category"`
	Match       string `json:"match"` // substring (default) | regex
}

// legacyBuiltinTranslations maps the original 32 shipped keywords (lowercased) to their exact
// original legacy Chinese translations so upgrading an older dictionary file preserves any
// user-edited custom translations instead of overwriting them.
var legacyBuiltinTranslations = map[string]string{
	"fatal exception":       "Java 进程致命未捕获异常（应用或系统服务崩溃）",
	"fatal signal":          "原生层致命信号崩溃（如 SIGSEGV=11 / SIGABRT=6）",
	"kernel panic":          "内核恐慌（严重内核错误，设备将重启）",
	"watchdog":              "系统看门狗超时（SystemServer 卡死触发重启）",
	"anr in":                "应用无响应（主线程阻塞超时）",
	"tombstone written":     "原生崩溃墓碑转储已生成",
	"outofmemoryerror":      "内存不足错误（OOM）",
	"avb_slot_verify":       "AVB 启动槽位校验流程",
	"error_verification":    "AVB 签名/哈希校验失败（常见于修改分区未重签或未禁用校验）",
	"error_rollback_index":  "AVB 防回滚索引低于设备基线（ARB 拦截）",
	"dm-verity":             "dm-verity 块级完整性校验（分区篡改会触发 I/O 错误或重启）",
	"verity_mode":           "dm-verity 校验模式（enforcing/logging/eio）",
	"vbmeta":                "Verified Boot 元数据分区",
	"avc: denied":           "SELinux 强制访问控制拒绝（请检查 file_contexts 标签与策略）",
	"selinux":               "SELinux 安全上下文与策略子系统",
	"enforcing":             "SELinux 强制模式（策略违规会被直接拦截）",
	"permissive":            "SELinux 宽容模式（仅记录 avc 警告不拦截）",
	"sys.boot_completed":    "系统启动完成标志属性（=1 表示成功进桌面）",
	"fs_mgr":                "文件系统挂载管理器（解析 fstab 并挂载各分区）",
	"failed to mount":       "分区挂载失败（文件系统损坏、EROFS 不兼容或上下文异常）",
	"mount_all":             "init 阶段批量挂载 fstab 分区",
	"zygote":                "Android 应用孵化器进程（反复退出说明存在卡米/bootloop）",
	"systemserver":          "Android 核心框架服务进程",
	"surfaceflinger":        "显示合成服务（黑屏/卡开机动画常见关联组件）",
	"bootanimation":         "开机动画播放进程",
	"packagemanager":        "包管理服务（精简预装或 GApps 权限错误常见报错点）",
	"privileged permission": "特权应用权限声明校验（privapp-permissions XML）",
	"vold":                  "存储卷与加密管理守护进程（FBE/FDE 解密与挂载）",
	"apexd":                 "APEX 模块挂载与激活守护进程",
	"erofs":                 "EROFS 只读压缩文件系统驱动",
	"ext4-fs error":         "ext4 文件系统内核错误（请复查 e2fsck 与块表）",
	"binder":                "Android 跨进程通信（IPC）机制",
}

// IsLegacyBuiltinDictionary reports whether entries have the exact legacy 32-keyword footprint
// (even if the user customized one or more translations in place).
func IsLegacyBuiltinDictionary(entries []DictEntry) bool {
	if len(entries) != len(legacyBuiltinTranslations) {
		return false
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		k := strings.ToLower(strings.TrimSpace(e.Keyword))
		if _, ok := legacyBuiltinTranslations[k]; !ok || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

// upgradeLegacyDictionary upgrades a legacy 32-entry dictionary to the expanded builtin set while
// strictly preserving any user-customized translation, category, or match mode.
func upgradeLegacyDictionary(legacy []DictEntry) []DictEntry {
	builtins := BuiltinDictionary()
	builtinByKey := make(map[string]DictEntry, len(builtins))
	for _, b := range builtins {
		builtinByKey[strings.ToLower(strings.TrimSpace(b.Keyword))] = b
	}
	preserved := make([]DictEntry, 0, len(legacy))
	for _, e := range legacy {
		lowKw := strings.ToLower(strings.TrimSpace(e.Keyword))
		origTrans := legacyBuiltinTranslations[lowKw]
		if e.Match == MatchSubstring && strings.TrimSpace(e.Translation) == origTrans {
			if upgraded, ok := builtinByKey[lowKw]; ok {
				preserved = append(preserved, upgraded)
				continue
			}
		}
		// User edited this legacy entry's translation or match mode -> keep verbatim!
		preserved = append(preserved, e)
	}
	merged, _ := MergeBuiltinDictionary(preserved)
	return merged
}

// BuiltinDictionary returns the comprehensive curated Android ROM/Kernel/Framework/Vendor English->Chinese glossary (240+ entries).
func BuiltinDictionary() []DictEntry {
	return []DictEntry{
		// ==================== 崩溃与异常 (crash) ====================
		{Keyword: "FATAL EXCEPTION", Translation: "Java 进程致命未捕获异常（应用或系统服务崩溃）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Fatal signal", Translation: "原生层致命信号崩溃（如 SIGSEGV=11 / SIGABRT=6）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Kernel panic", Translation: "内核恐慌（严重内核错误，设备将立即重启）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Watchdog", Translation: "系统看门狗超时（SystemServer 阻塞卡死触发重启）", Category: "crash", Match: MatchSubstring},
		{Keyword: "ANR in", Translation: "应用无响应（主线程阻塞超时）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Tombstone written", Translation: "原生崩溃墓碑转储文件已生成", Category: "crash", Match: MatchSubstring},
		{Keyword: "OutOfMemoryError", Translation: "内存不足错误（OOM 堆内存耗尽）", Category: "crash", Match: MatchSubstring},
		{Keyword: "StackOverflowError", Translation: "栈溢出错误（无限递归或调用栈过深）", Category: "crash", Match: MatchSubstring},
		{Keyword: "NullPointerException", Translation: "空指针异常（尝试访问 null 对象）", Category: "crash", Match: MatchSubstring},
		{Keyword: "ClassNotFoundException", Translation: "找不到类异常（缺少依赖库、DEX 损坏或精简过度）", Category: "crash", Match: MatchSubstring},
		{Keyword: "NoClassDefFoundError", Translation: "类定义缺失错误（运行时找不到编译期依赖的类）", Category: "crash", Match: MatchSubstring},
		{Keyword: "NoSuchMethodError", Translation: "找不到方法错误（框架版本不匹配或 Hook 冲突）", Category: "crash", Match: MatchSubstring},
		{Keyword: "NoSuchFieldError", Translation: "找不到字段错误（系统类结构变更导致不兼容）", Category: "crash", Match: MatchSubstring},
		{Keyword: "UnsatisfiedLinkError", Translation: "原生 JNI 动态库加载失败（缺失 .so 或 ABI 架构不匹配）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SecurityException", Translation: "安全权限异常（缺少系统/特权权限或签名校验未通过）", Category: "crash", Match: MatchSubstring},
		{Keyword: "IllegalStateException", Translation: "非法状态异常（组件生命周期或对象状态错误）", Category: "crash", Match: MatchSubstring},
		{Keyword: "IllegalArgumentException", Translation: "非法参数异常（传入参数值不合法）", Category: "crash", Match: MatchSubstring},
		{Keyword: "IndexOutOfBoundsException", Translation: "数组或列表索引越界异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "RuntimeException", Translation: "运行时未检查异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "IOException", Translation: "输入/输出（I/O）读写异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "FileNotFoundException", Translation: "找不到目标文件异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "SQLiteException", Translation: "SQLite 数据库读写或结构异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "RemoteException", Translation: "跨进程 Binder 远程调用异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "DeadObjectException", Translation: "Binder 远端目标进程已死亡（对象失效）", Category: "crash", Match: MatchSubstring},
		{Keyword: "TransactionTooLargeException", Translation: "Binder 跨进程传输数据超过 1MB 上限", Category: "crash", Match: MatchSubstring},
		{Keyword: "TimeoutException", Translation: "操作等待超时异常", Category: "crash", Match: MatchSubstring},
		{Keyword: "BadTokenException", Translation: "无效窗口令牌异常（Activity 已销毁但仍尝试弹窗）", Category: "crash", Match: MatchSubstring},
		{Keyword: "WindowLeaked", Translation: "窗口泄漏（Activity 退出时未关闭 Dialog）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SIGSEGV", Translation: "段错误信号（非法内存读写/空指针解引用）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SIGABRT", Translation: "进程异常中止信号（断言失败或主动 abort）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SIGBUS", Translation: "总线错误信号（内存对齐错误或 mmap 文件损坏）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SIGKILL", Translation: "强制杀死信号（通常由 LMKD 杀后台或系统强停）", Category: "crash", Match: MatchSubstring},
		{Keyword: "SIGSYS", Translation: "非法系统调用信号（被 Seccomp 沙盒拦截）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Abort message", Translation: "原生层崩溃中止原因说明", Category: "crash", Match: MatchSubstring},
		{Keyword: "Shutting down VM", Translation: "Android 虚拟机因未捕获异常正在终止", Category: "crash", Match: MatchSubstring},
		{Keyword: "backtrace:", Translation: "原生崩溃调用栈回溯开始", Category: "crash", Match: MatchSubstring},
		{Keyword: "Caused by:", Translation: "异常根本原因（嵌套异常源头）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Input dispatching timed out", Translation: "输入事件分发超时（常见 ANR 直接诱因）", Category: "crash", Match: MatchSubstring},
		{Keyword: "Broadcast of Intent", Translation: "广播接收器处理超时（Broadcast ANR）", Category: "crash", Match: MatchSubstring},

		// ==================== AVB / 启动校验 (avb) ====================
		{Keyword: "avb_slot_verify", Translation: "AVB 启动槽位完整性校验流程", Category: "avb", Match: MatchSubstring},
		{Keyword: "ERROR_VERIFICATION", Translation: "AVB 签名/哈希校验失败（常见于修改分区未重签或未禁用校验）", Category: "avb", Match: MatchSubstring},
		{Keyword: "ERROR_ROLLBACK_INDEX", Translation: "AVB 防回滚索引低于设备基线（ARB 拦截）", Category: "avb", Match: MatchSubstring},
		{Keyword: "dm-verity", Translation: "dm-verity 块级完整性校验（分区篡改会触发 I/O 错误或重启）", Category: "avb", Match: MatchSubstring},
		{Keyword: "verity_mode", Translation: "dm-verity 校验模式（enforcing/logging/eio）", Category: "avb", Match: MatchSubstring},
		{Keyword: "vbmeta", Translation: "Verified Boot 校验元数据分区", Category: "avb", Match: MatchSubstring},
		{Keyword: "verifiedbootstate", Translation: "启动验证状态（green=官方锁机 / orange=已解锁）", Category: "avb", Match: MatchSubstring},
		{Keyword: "Keymaster", Translation: "硬件安全密钥管理服务（Keymaster HAL）", Category: "avb", Match: MatchSubstring},
		{Keyword: "KeyMint", Translation: "Android 12+ 新一代硬件安全密钥服务（KeyMint HAL）", Category: "avb", Match: MatchSubstring},
		{Keyword: "StrongBox", Translation: "独立安全芯片（StrongBox 硬件级密钥证明）", Category: "avb", Match: MatchSubstring},
		{Keyword: "Attestation", Translation: "设备完整性/密钥证明校验", Category: "avb", Match: MatchSubstring},

		// ==================== SELinux 安全策略 (selinux) ====================
		{Keyword: "avc: denied", Translation: "SELinux 强制访问控制拒绝（请检查 file_contexts 标签与策略）", Category: "selinux", Match: MatchSubstring},
		{Keyword: "SELinux", Translation: "SELinux 安全上下文与策略子系统", Category: "selinux", Match: MatchSubstring},
		{Keyword: "enforcing", Translation: "SELinux 强制模式（策略违规会被直接拦截）", Category: "selinux", Match: MatchSubstring},
		{Keyword: "permissive", Translation: "SELinux 宽容模式（仅记录 avc 警告不拦截）", Category: "selinux", Match: MatchSubstring},
		{Keyword: "file_contexts", Translation: "SELinux 文件路径安全标签映射表", Category: "selinux", Match: MatchSubstring},
		{Keyword: "sepolicy", Translation: "SELinux 安全策略规则库", Category: "selinux", Match: MatchSubstring},
		{Keyword: "u:object_r:unlabeled", Translation: "文件丢失 SELinux 标签（unlabeled，打包未保留上下文常见错误）", Category: "selinux", Match: MatchSubstring},
		{Keyword: "type=1400", Translation: "内核 SELinux AVC 审计日志记录", Category: "selinux", Match: MatchSubstring},

		// ==================== 开机与引导 (boot) ====================
		{Keyword: "sys.boot_completed", Translation: "系统启动完成标志属性（=1 表示成功进入系统）", Category: "boot", Match: MatchSubstring},
		{Keyword: "fs_mgr", Translation: "文件系统挂载管理器（解析 fstab 并挂载各分区）", Category: "boot", Match: MatchSubstring},
		{Keyword: "Failed to mount", Translation: "分区挂载失败（文件系统损坏、EROFS 不兼容或上下文异常）", Category: "boot", Match: MatchSubstring},
		{Keyword: "Unable to mount", Translation: "无法挂载指定分区", Category: "boot", Match: MatchSubstring},
		{Keyword: "mount_all", Translation: "init 阶段按 fstab 批量挂载系统分区", Category: "boot", Match: MatchSubstring},
		{Keyword: "fstab", Translation: "Android 分区挂载表配置文件", Category: "boot", Match: MatchSubstring},
		{Keyword: "zygote", Translation: "Android 应用孵化器进程（反复退出说明存在卡米/bootloop）", Category: "boot", Match: MatchSubstring},
		{Keyword: "SystemServer", Translation: "Android 核心框架服务总控进程", Category: "boot", Match: MatchSubstring},
		{Keyword: "SurfaceFlinger", Translation: "显示图层合成服务（黑屏/卡开机动画常见关联组件）", Category: "boot", Match: MatchSubstring},
		{Keyword: "BootAnimation", Translation: "开机动画播放进程", Category: "boot", Match: MatchSubstring},
		{Keyword: "first_stage_init", Translation: "Init 第一阶段引导（挂载核心动态分区与早期设备）", Category: "boot", Match: MatchSubstring},
		{Keyword: "second_stage_init", Translation: "Init 第二阶段引导（加载 SELinux 策略与系统属性）", Category: "boot", Match: MatchSubstring},
		{Keyword: "post-fs-data", Translation: "Init 阶段：/data 分区挂载完成后的初始化脚本", Category: "boot", Match: MatchSubstring},
		{Keyword: "late-fs", Translation: "Init 阶段：延迟文件系统挂载阶段", Category: "boot", Match: MatchSubstring},
		{Keyword: "boot_progress_", Translation: "开机进度里程碑事件打点", Category: "boot", Match: MatchSubstring},
		{Keyword: "apexd", Translation: "APEX 模块化系统组件挂载与激活守护进程", Category: "boot", Match: MatchSubstring},
		{Keyword: "update_engine", Translation: "A/B 无缝 OTA 系统更新引擎", Category: "boot", Match: MatchSubstring},
		{Keyword: "snapuserd", Translation: "Virtual A/B 虚拟分区快照合并守护进程", Category: "boot", Match: MatchSubstring},
		{Keyword: "Control message", Translation: "Init 控制消息（启动/停止系统服务指令）", Category: "boot", Match: MatchSubstring},

		// ==================== 文件系统与 POSIX 错误 (filesystem) ====================
		{Keyword: "erofs", Translation: "EROFS 只读高压缩文件系统驱动", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "EXT4-fs error", Translation: "ext4 文件系统内核错误（请复查 e2fsck 与镜像完整性）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "EXT4-fs", Translation: "ext4 文件系统内核驱动消息", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "F2FS-fs", Translation: "F2FS 闪存文件系统内核驱动消息（常见于 /data 分区）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "overlayfs", Translation: "OverlayFS 叠加挂载层（常见于模块挂载/调试覆盖）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "vold", Translation: "存储卷与加密管理守护进程（FBE 解密与 SD/USB 挂载）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "StorageManager", Translation: "存储空间与挂载卷管理服务", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "MediaProvider", Translation: "媒体库与分区存储（Scoped Storage / FUSE）提供者", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Read-only file system", Translation: "只读文件系统（无法写入，分区未重新挂载为读写或为 EROFS）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "No space left on device", Translation: "设备存储空间已满（ENOSPC）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Permission denied", Translation: "权限被拒绝（EACCES，检查 UID/GID 或 SELinux 策略）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "No such file or directory", Translation: "目标文件或目录不存在（ENOENT）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Input/output error", Translation: "底层 I/O 读写错误（EIO，可能存在块损坏或 verity 拦截）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Device or resource busy", Translation: "设备或资源正忙（EBUSY，文件被占用或分区未卸载）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Invalid argument", Translation: "无效参数（EINVAL，常见于内核不支持挂载参数或压缩算法）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Broken pipe", Translation: "管道或连接已意外断开（EPIPE）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Too many open files", Translation: "进程打开文件描述符数量达到上限（EMFILE，FD 泄漏）", Category: "filesystem", Match: MatchSubstring},
		{Keyword: "Operation not permitted", Translation: "当前权限不允许执行此操作（EPERM）", Category: "filesystem", Match: MatchSubstring},

		// ==================== 动态链接与隐藏 API (linker) ====================
		{Keyword: "dlopen failed", Translation: "原生动态库加载失败（缺失依赖 .so、符号未定义或命名空间隔离）", Category: "linker", Match: MatchSubstring},
		{Keyword: "CANNOT LINK EXECUTABLE", Translation: "原生可执行程序动态链接失败", Category: "linker", Match: MatchSubstring},
		{Keyword: "undefined symbol", Translation: "未定义的动态库符号（SO 库版本不匹配）", Category: "linker", Match: MatchSubstring},
		{Keyword: "Accessing hidden method", Translation: "应用正在反射访问 Android 受限隐藏方法（Hidden API）", Category: "linker", Match: MatchSubstring},
		{Keyword: "Accessing hidden field", Translation: "应用正在反射访问 Android 受限隐藏字段（Hidden API）", Category: "linker", Match: MatchSubstring},
		{Keyword: "hiddenapi", Translation: "Android 非 SDK 隐藏接口访问控制机制", Category: "linker", Match: MatchSubstring},

		// ==================== 进程、活动与组件管理 (activity) ====================
		{Keyword: "ActivityManager", Translation: "活动管理服务（进程调度、组件生命周期与内存回收）", Category: "activity", Match: MatchSubstring},
		{Keyword: "ActivityTaskManager", Translation: "活动任务栈管理服务（页面跳转、多窗口与分屏）", Category: "activity", Match: MatchSubstring},
		{Keyword: "WindowManager", Translation: "窗口管理服务（窗口层级、旋转、动画与焦点）", Category: "activity", Match: MatchSubstring},
		{Keyword: "PackageManager", Translation: "应用包管理服务（安装解析、权限校验与组件查询）", Category: "activity", Match: MatchSubstring},
		{Keyword: "Privileged permission", Translation: "特权应用权限声明校验（需在 privapp-permissions XML 中白名单授权）", Category: "activity", Match: MatchSubstring},
		{Keyword: "Permission Denial", Translation: "系统组件访问权限被拒绝", Category: "activity", Match: MatchSubstring},
		{Keyword: "Force stopping", Translation: "系统正在强制停止目标应用进程", Category: "activity", Match: MatchSubstring},
		{Keyword: "Scheduling restart of crashed service", Translation: "服务崩溃后已排程延迟重启", Category: "activity", Match: MatchSubstring},
		{Keyword: "Unable to start activity", Translation: "无法启动目标 Activity 页面", Category: "activity", Match: MatchSubstring},
		{Keyword: "Unable to start service", Translation: "无法启动目标后台服务", Category: "activity", Match: MatchSubstring},
		{Keyword: "BroadcastQueue", Translation: "系统广播分发队列", Category: "activity", Match: MatchSubstring},
		{Keyword: "ContentProvider", Translation: "跨应用内容提供者（数据共享接口）", Category: "activity", Match: MatchSubstring},
		{Keyword: "JobScheduler", Translation: "后台定时/条件任务调度服务", Category: "activity", Match: MatchSubstring},
		{Keyword: "AlarmManager", Translation: "系统定时唤醒闹钟服务", Category: "activity", Match: MatchSubstring},
		{Keyword: "AppOps", Translation: "应用隐私行为权限控制服务（AppOpsManager）", Category: "activity", Match: MatchSubstring},
		{Keyword: "NotificationManager", Translation: "系统通知栏管理服务", Category: "activity", Match: MatchSubstring},
		{Keyword: "UsageStatsService", Translation: "应用使用时长与前后台活跃统计服务", Category: "activity", Match: MatchSubstring},

		// ==================== UI、渲染、触控与显示 (ui_graphics) ====================
		{Keyword: "Choreographer", Translation: "UI 帧渲染垂直同步（VSync）调度器", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "OpenGLRenderer", Translation: "Android HWUI 硬件加速渲染引擎", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "BLASTBufferQueue", Translation: "图形缓冲区队列（应用绘制与 SurfaceFlinger 合成桥梁）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "BufferQueue", Translation: "图形帧缓冲队列", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "ViewRootImpl", Translation: "窗口视图树根节点（布局测量、绘制与输入事件分发）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "InputDispatcher", Translation: "系统触控与按键输入事件分发器", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "InputReader", Translation: "底层触摸屏与实体按键事件读取线程", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "InputMethodManager", Translation: "软键盘/输入法管理服务", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "InsetsController", Translation: "状态栏/导航栏/键盘安全区域（Insets）控制器", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "DisplayManager", Translation: "屏幕显示管理服务（分辨率、刷新率与多屏投屏）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "DisplayPowerController", Translation: "屏幕亮灭、自动亮度与息屏显示（AOD）控制器", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "Keyguard", Translation: "锁屏界面服务（密码/指纹/通知锁屏）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "BiometricService", Translation: "生物识别统一认证服务（指纹/人脸）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "FingerprintService", Translation: "指纹识别服务", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "SystemUI", Translation: "系统界面进程（状态栏、控制中心、锁屏与导航栏）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "Vulkan", Translation: "Vulkan 底层高性能图形 API", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "Adreno", Translation: "高通 Adreno GPU 图形驱动", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "EGL", Translation: "OpenGL ES 窗口表面与图形上下文接口（EGL）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "hwcomposer", Translation: "硬件图层合成器（HWC HAL，控制屏幕送显）", Category: "ui_graphics", Match: MatchSubstring},
		{Keyword: "gralloc", Translation: "图形显存分配器（Gralloc HAL）", Category: "ui_graphics", Match: MatchSubstring},

		// ==================== ART 虚拟机与性能 (art) ====================
		{Keyword: "dex2oat", Translation: "ART 字节码预先编译工具（DEX → OAT/VDEX）", Category: "art", Match: MatchSubstring},
		{Keyword: "Background concurrent", Translation: "ART 后台并发垃圾回收（GC）", Category: "art", Match: MatchSubstring},
		{Keyword: "Explicit concurrent", Translation: "应用主动触发的并发垃圾回收（System.gc）", Category: "art", Match: MatchSubstring},
		{Keyword: "Alloc concurrent", Translation: "内存分配压力触发的垃圾回收（GC）", Category: "art", Match: MatchSubstring},
		{Keyword: "ClassLoader", Translation: "Java/DEX 类加载器", Category: "art", Match: MatchSubstring},
		{Keyword: "VerifyError", Translation: "ART 字节码校验失败（可能由 DEX 修改或 Smali 语法错误导致）", Category: "art", Match: MatchSubstring},
		{Keyword: "StrictMode", Translation: "严苛模式告警（主线程违规执行磁盘或网络 I/O）", Category: "art", Match: MatchSubstring},
		{Keyword: "Slow Looper", Translation: "主线程消息循环处理过慢（易引起掉帧卡顿）", Category: "art", Match: MatchSubstring},
		{Keyword: "Slow dispatch", Translation: "消息派发耗时过长", Category: "art", Match: MatchSubstring},
		{Keyword: "Slow delivery", Translation: "消息投递排队延迟过长", Category: "art", Match: MatchSubstring},

		// ==================== 电源、电池与温控 (power) ====================
		{Keyword: "PowerManagerService", Translation: "电源管理服务（休眠、唤醒、亮屏与 WakeLock 唤醒锁）", Category: "power", Match: MatchSubstring},
		{Keyword: "Going to sleep", Translation: "设备正在进入灭屏休眠状态", Category: "power", Match: MatchSubstring},
		{Keyword: "Waking up from", Translation: "设备正在从休眠状态唤醒亮屏", Category: "power", Match: MatchSubstring},
		{Keyword: "Screen turned on", Translation: "屏幕已点亮", Category: "power", Match: MatchSubstring},
		{Keyword: "Screen turned off", Translation: "屏幕已熄灭", Category: "power", Match: MatchSubstring},
		{Keyword: "WakeLock", Translation: "唤醒锁（阻止 CPU 或屏幕休眠的锁机制）", Category: "power", Match: MatchSubstring},
		{Keyword: "BatteryService", Translation: "电池电量、充电状态与温度监控服务", Category: "power", Match: MatchSubstring},
		{Keyword: "healthd", Translation: "电池健康与充电底层守护进程", Category: "power", Match: MatchSubstring},
		{Keyword: "DeviceIdleController", Translation: "Doze 深度打盹省电模式控制器", Category: "power", Match: MatchSubstring},
		{Keyword: "thermal", Translation: "机身温度监控与温控降频子系统", Category: "power", Match: MatchSubstring},
		{Keyword: "PowerHAL", Translation: "电源性能调频硬件抽象层（CPU/GPU 升频与能效提示）", Category: "power", Match: MatchSubstring},

		// ==================== 网络、Wi-Fi、基带与蓝牙 (network) ====================
		{Keyword: "ConnectivityService", Translation: "全局网络连接管理服务（Wi-Fi/蜂窝切换与网络评分）", Category: "network", Match: MatchSubstring},
		{Keyword: "NetworkAgent", Translation: "网络通道代理（上报网络连通性与链路属性）", Category: "network", Match: MatchSubstring},
		{Keyword: "WifiService", Translation: "Wi-Fi 连接与扫描管理服务", Category: "network", Match: MatchSubstring},
		{Keyword: "wpa_supplicant", Translation: "Wi-Fi 认证与加密连接守护进程", Category: "network", Match: MatchSubstring},
		{Keyword: "hostapd", Translation: "便携式 Wi-Fi 热点守护进程", Category: "network", Match: MatchSubstring},
		{Keyword: "netd", Translation: "网络底层守护进程（路由、防火墙、NAT 与 DNS）", Category: "network", Match: MatchSubstring},
		{Keyword: "DnsResolver", Translation: "系统 DNS 域名解析服务", Category: "network", Match: MatchSubstring},
		{Keyword: "Telephony", Translation: "蜂窝移动通信与通话管理框架", Category: "network", Match: MatchSubstring},
		{Keyword: "RILJ", Translation: "无线电接口层 Java 客户端（与基带 Modem 通信）", Category: "network", Match: MatchSubstring},
		{Keyword: "CarrierConfig", Translation: "运营商网络配置服务（5G/VoLTE/APN 参数）", Category: "network", Match: MatchSubstring},
		{Keyword: "Bluetooth", Translation: "蓝牙协议栈与设备连接服务", Category: "network", Match: MatchSubstring},
		{Keyword: "NfcService", Translation: "NFC 近场通信与卡模拟服务", Category: "network", Match: MatchSubstring},
		{Keyword: "GnssLocationProvider", Translation: "GPS/北斗卫星定位（GNSS）服务", Category: "network", Match: MatchSubstring},
		{Keyword: "LocationManager", Translation: "系统定位位置管理服务", Category: "network", Match: MatchSubstring},
		{Keyword: "SocketTimeoutException", Translation: "网络套接字读写超时", Category: "network", Match: MatchSubstring},
		{Keyword: "UnknownHostException", Translation: "无法解析域名（无网络或 DNS 失败）", Category: "network", Match: MatchSubstring},
		{Keyword: "ConnectException", Translation: "TCP 网络连接被拒绝或无法建立", Category: "network", Match: MatchSubstring},
		{Keyword: "SSLException", Translation: "HTTPS/TLS 安全证书或握手异常", Category: "network", Match: MatchSubstring},

		// ==================== 音频、视频与相机 (media) ====================
		{Keyword: "AudioFlinger", Translation: "底层音频混音与硬件输出引擎", Category: "media", Match: MatchSubstring},
		{Keyword: "AudioPolicyManager", Translation: "音频路由策略管理（扬声器/耳机/蓝牙通道切换）", Category: "media", Match: MatchSubstring},
		{Keyword: "AudioTrack", Translation: "音频播放数据流轨道", Category: "media", Match: MatchSubstring},
		{Keyword: "AudioRecord", Translation: "麦克风录音采集流", Category: "media", Match: MatchSubstring},
		{Keyword: "MediaCodec", Translation: "硬解/软解音视频编解码器", Category: "media", Match: MatchSubstring},
		{Keyword: "CCodec", Translation: "Codec2 新一代硬件视频编解码组件", Category: "media", Match: MatchSubstring},
		{Keyword: "MediaPlayer", Translation: "系统多媒体播放器组件", Category: "media", Match: MatchSubstring},
		{Keyword: "CameraService", Translation: "系统相机守护服务（管理传感器与拍照/录像会话）", Category: "media", Match: MatchSubstring},
		{Keyword: "Camera3", Translation: "Camera HAL3 底层相机管线", Category: "media", Match: MatchSubstring},
		{Keyword: "CameraManager", Translation: "应用层相机设备管理接口", Category: "media", Match: MatchSubstring},
		{Keyword: "Widevine", Translation: "Google Widevine DRM 数字版权加密组件（L1/L3 级别）", Category: "media", Match: MatchSubstring},
		{Keyword: "MediaDrm", Translation: "流媒体 DRM 版权解密接口", Category: "media", Match: MatchSubstring},

		// ==================== 核心系统与守护进程 (system) ====================
		{Keyword: "Binder", Translation: "Android 跨进程通信（IPC）机制", Category: "system", Match: MatchSubstring},
		{Keyword: "ServiceManager", Translation: "Binder 系统服务注册与查找中心", Category: "system", Match: MatchSubstring},
		{Keyword: "hwservicemanager", Translation: "HIDL 硬件抽象层服务管理器", Category: "system", Match: MatchSubstring},
		{Keyword: "IPCThreadState", Translation: "Binder 跨进程通信线程状态", Category: "system", Match: MatchSubstring},
		{Keyword: "lmkd", Translation: "低内存杀手守护进程（内存吃紧时自动查杀后台进程）", Category: "system", Match: MatchSubstring},
		{Keyword: "SettingsProvider", Translation: "系统设置项（Global/System/Secure）存储服务", Category: "system", Match: MatchSubstring},
		{Keyword: "UserManager", Translation: "多用户、工作资料与分身空间管理服务", Category: "system", Match: MatchSubstring},
		{Keyword: "AccountManager", Translation: "系统账户与登录凭据管理服务", Category: "system", Match: MatchSubstring},
		{Keyword: "LockSettingsService", Translation: "锁屏密码、图案与生物凭据校验存储服务", Category: "system", Match: MatchSubstring},
		{Keyword: "Keystore", Translation: "Android 密钥库服务（应用加解密与证书存储）", Category: "system", Match: MatchSubstring},
		{Keyword: "Gatekeeper", Translation: "锁屏密码硬件级哈希校验服务", Category: "system", Match: MatchSubstring},
		{Keyword: "SensorService", Translation: "加速度/陀螺仪/光线/距离等传感器融合服务", Category: "system", Match: MatchSubstring},
		{Keyword: "VibratorService", Translation: "线性马达与震动反馈服务", Category: "system", Match: MatchSubstring},
		{Keyword: "UsbDeviceManager", Translation: "USB 连接模式管理（MTP/ADB/充电/网络共享）", Category: "system", Match: MatchSubstring},
		{Keyword: "adbd", Translation: "ADB 调试桥设备端守护进程", Category: "system", Match: MatchSubstring},
		{Keyword: "logd", Translation: "系统日志环形缓冲区守护进程", Category: "system", Match: MatchSubstring},
		{Keyword: "installd", Translation: "应用数据目录创建与 DEX 优化安装守护进程", Category: "system", Match: MatchSubstring},
		{Keyword: "ueventd", Translation: "内核设备节点热插拔与权限初始化守护进程", Category: "system", Match: MatchSubstring},
		{Keyword: "DropBoxManager", Translation: "系统崩溃与异常诊断日志归档服务", Category: "system", Match: MatchSubstring},
		{Keyword: "tombstoned", Translation: "原生崩溃墓碑采集守护进程", Category: "system", Match: MatchSubstring},

		// ==================== Root / 框架 / 完整性 (root) ====================
		{Keyword: "Magisk", Translation: "Magisk Root 框架与挂载模块系统", Category: "root", Match: MatchSubstring},
		{Keyword: "Zygisk", Translation: "Zygisk（注入 Zygote 进程的模块化框架）", Category: "root", Match: MatchSubstring},
		{Keyword: "KernelSU", Translation: "KernelSU 内核级 Root 授权框架", Category: "root", Match: MatchSubstring},
		{Keyword: "APatch", Translation: "APatch 内核补丁 Root 框架", Category: "root", Match: MatchSubstring},
		{Keyword: "LSPosed", Translation: "LSPosed（基于 Zygisk 的 Hook 框架）", Category: "root", Match: MatchSubstring},
		{Keyword: "PlayIntegrity", Translation: "Google Play Integrity 设备完整性检测", Category: "root", Match: MatchSubstring},
		{Keyword: "TrickyStore", Translation: "TrickyStore 密钥证明拦截/伪装模块", Category: "root", Match: MatchSubstring},

		// ==================== 厂商与芯片平台 (vendor) ====================
		{Keyword: "Miui", Translation: "小米 MIUI / 澎湃 OS 定制系统组件", Category: "vendor", Match: MatchSubstring},
		{Keyword: "HyperOS", Translation: "小米澎湃 OS 系统服务", Category: "vendor", Match: MatchSubstring},
		{Keyword: "PowerKeeper", Translation: "小米电量和性能省电策略服务（温控/后台限制）", Category: "vendor", Match: MatchSubstring},
		{Keyword: "Joyose", Translation: "小米游戏性能与云控温控调度服务", Category: "vendor", Match: MatchSubstring},
		{Keyword: "Oplus", Translation: "OPPO / 一加 / 真我 ColorOS 定制系统组件", Category: "vendor", Match: MatchSubstring},
		{Keyword: "Samsung", Translation: "三星 OneUI 定制系统组件", Category: "vendor", Match: MatchSubstring},
		{Keyword: "Knox", Translation: "三星 Knox 安全防护与熔断校验体系", Category: "vendor", Match: MatchSubstring},
		{Keyword: "qseecom", Translation: "高通 TrustZone 可信执行环境通信驱动（QSEE）", Category: "vendor", Match: MatchSubstring},
		{Keyword: "qcom", Translation: "高通（Qualcomm）芯片平台底层组件", Category: "vendor", Match: MatchSubstring},
		{Keyword: "mtk_", Translation: "联发科（MediaTek）芯片平台底层组件", Category: "vendor", Match: MatchSubstring},
	}
}

// MergeBuiltinDictionary appends any newly added builtin entries to existing without removing or
// modifying the user's custom entries. Returns the merged slice and the number of added entries.
func MergeBuiltinDictionary(existing []DictEntry) ([]DictEntry, int) {
	seen := make(map[string]bool, len(existing)+256)
	out := make([]DictEntry, 0, len(existing)+256)
	for _, e := range existing {
		m := strings.ToLower(strings.TrimSpace(e.Match))
		if m == "" {
			m = MatchSubstring
		}
		key := m + "|" + strings.ToLower(strings.TrimSpace(e.Keyword))
		seen[key] = true
		out = append(out, e)
	}
	added := 0
	for _, b := range BuiltinDictionary() {
		key := b.Match + "|" + strings.ToLower(b.Keyword)
		if !seen[key] {
			seen[key] = true
			out = append(out, b)
			added++
		}
	}
	return out, added
}

// ValidateDictionary validates and normalizes a list of keyword dictionary entries.
func ValidateDictionary(entries []DictEntry) ([]DictEntry, error) {
	if len(entries) > maxDictEntries {
		return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("关键词词典超过上限（最多 %d 条）。", maxDictEntries), "")
	}
	out := make([]DictEntry, 0, len(entries))
	for i, e := range entries {
		kw := strings.TrimSpace(e.Keyword)
		tr := strings.TrimSpace(e.Translation)
		if kw == "" || tr == "" {
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("词典第 %d 条缺少关键词或中文释义。", i+1), "")
		}
		matchMode := strings.ToLower(strings.TrimSpace(e.Match))
		if matchMode == "" {
			matchMode = MatchSubstring
		}
		if matchMode != MatchSubstring && matchMode != MatchRegex {
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("词典第 %d 条匹配模式无效：%s（仅支持 substring / regex）。", i+1, e.Match), e.Match)
		}
		if matchMode == MatchRegex {
			if _, err := regexp.Compile(kw); err != nil {
				return nil, apperr.Wrap(apperr.CodeConfigParseFailed, fmt.Sprintf("词典第 %d 条正则表达式语法错误：%s", i+1, kw), kw, err)
			}
		}
		cat := strings.TrimSpace(e.Category)
		if cat == "" {
			cat = "custom"
		}
		out = append(out, DictEntry{
			Keyword:     kw,
			Translation: tr,
			Category:    cat,
			Match:       matchMode,
		})
	}
	return out, nil
}

// LoadDictionary loads dictionary JSON from path; returns BuiltinDictionary if path does not exist yet.
func LoadDictionary(path string) ([]DictEntry, error) {
	cleanPath := filepath.Clean(path)
	st, err := os.Stat(cleanPath)
	if os.IsNotExist(err) {
		return BuiltinDictionary(), nil
	}
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取关键词词典文件。", cleanPath, err)
	}
	if st.Size() > maxDictBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "词典文件超过 4 MiB 限制。", cleanPath)
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取关键词词典失败。", cleanPath, err)
	}
	var entries []DictEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "关键词词典 JSON 格式无效。", cleanPath, err)
	}
	norm, err := ValidateDictionary(entries)
	if err != nil {
		return nil, err
	}
	// Transparently upgrade legacy 32-entry files to the expanded builtin dictionary while
	// strictly preserving any user-customized translations on those legacy entries.
	if IsLegacyBuiltinDictionary(norm) {
		return upgradeLegacyDictionary(norm), nil
	}
	return norm, nil
}

// SaveDictionary validates and atomically writes dictionary entries as pretty JSON.
func SaveDictionary(path string, entries []DictEntry) ([]DictEntry, error) {
	normalized, err := ValidateDictionary(entries)
	if err != nil {
		return nil, err
	}
	cleanPath := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建词典配置目录。", cleanPath, err)
	}
	raw, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return nil, err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(cleanPath), ".omniforge-dict-*.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建词典临时文件。", cleanPath, err)
	}
	tmpPath := tmpFile.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(raw); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "写入词典文件失败。", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "刷盘词典临时文件失败。", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭词典临时文件失败。", tmpPath, err)
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return nil, apperr.Wrap(apperr.CodeLogPersistFailed, "保存词典文件失败。", cleanPath, err)
	}
	ok = true
	return normalized, nil
}

// ExportTranslatedLines reads raw log lines and writes a separate translated log file atomically to dstPath,
// preserving every original raw line verbatim and appending Chinese translation notes.
func ExportTranslatedLines(lines []string, entries []DictEntry, dstPath string) (matchedLines int, err error) {
	tr, err := NewTranslator(entries)
	if err != nil {
		return 0, err
	}
	cleanDst := filepath.Clean(dstPath)
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建翻译日志输出目录。", cleanDst, err)
	}
	f, err := os.CreateTemp(filepath.Dir(cleanDst), ".omniforge-trans-*.tmp")
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建翻译日志临时文件。", cleanDst, err)
	}
	tmpPath := f.Name()
	success := false
	defer func() {
		if !success {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	bw := bufio.NewWriterSize(f, 256<<10)
	for _, line := range lines {
		outLine, hits := tr.AnnotateLine(line)
		if hits > 0 {
			matchedLines++
		}
		if _, wErr := bw.WriteString(outLine + "\n"); wErr != nil {
			return matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "写入翻译日志失败。", cleanDst, wErr)
		}
	}
	if err := bw.Flush(); err != nil {
		return matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "刷盘翻译日志失败。", cleanDst, err)
	}
	if err := f.Sync(); err != nil {
		return matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "同步翻译日志临时文件失败。", cleanDst, err)
	}
	if err := f.Close(); err != nil {
		return matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭翻译日志临时文件失败。", cleanDst, err)
	}
	if err := os.Rename(tmpPath, cleanDst); err != nil {
		return matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "保存翻译日志文件失败。", cleanDst, err)
	}
	success = true
	return matchedLines, nil
}

// ExportTranslatedFromReader streams arbitrarily large raw logcat files line-by-line (no 20,000-line
// memory cap and no single-line scanner token cap), writing an atomic translated log file to dstPath.
func ExportTranslatedFromReader(r io.Reader, entries []DictEntry, dstPath string) (totalLines int, matchedLines int, err error) {
	tr, err := NewTranslator(entries)
	if err != nil {
		return 0, 0, err
	}
	cleanDst := filepath.Clean(dstPath)
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return 0, 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建翻译日志输出目录。", cleanDst, err)
	}
	f, err := os.CreateTemp(filepath.Dir(cleanDst), ".omniforge-trans-*.tmp")
	if err != nil {
		return 0, 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建翻译日志临时文件。", cleanDst, err)
	}
	tmpPath := f.Name()
	success := false
	defer func() {
		if !success {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	br := bufio.NewReaderSize(r, 256<<10)
	bw := bufio.NewWriterSize(f, 256<<10)
	for {
		line, rErr := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			totalLines++
			outLine, hits := tr.AnnotateLine(trimmed)
			if hits > 0 {
				matchedLines++
			}
			if _, wErr := bw.WriteString(outLine + "\n"); wErr != nil {
				return totalLines, matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "写入翻译日志失败。", cleanDst, wErr)
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return totalLines, matchedLines, apperr.Wrap(apperr.CodeCorruptedInput, "读取原始日志文件失败。", cleanDst, rErr)
		}
	}
	if err := bw.Flush(); err != nil {
		return totalLines, matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "刷盘翻译日志失败。", cleanDst, err)
	}
	if err := f.Sync(); err != nil {
		return totalLines, matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "同步翻译日志临时文件失败。", cleanDst, err)
	}
	if err := f.Close(); err != nil {
		return totalLines, matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭翻译日志临时文件失败。", cleanDst, err)
	}
	if err := os.Rename(tmpPath, cleanDst); err != nil {
		return totalLines, matchedLines, apperr.Wrap(apperr.CodeLogPersistFailed, "保存翻译日志文件失败。", cleanDst, err)
	}
	success = true
	return totalLines, matchedLines, nil
}
