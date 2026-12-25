package devicelog

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

type compiledRule struct {
	entry    DictEntry
	kwLow    string
	re       *regexp.Regexp
	isCustom bool
}

// Translator implements OmniForge's pure-offline 3-layer Android log translation engine:
//   - Layer 1: Structured sentence-level regex templates (capture groups -> natural Chinese)
//   - Layer 2: User custom dictionary rules + 240+ curated builtin glossary rules
//   - Layer 3: Android/Kernel/Vendor Tag module map (150+ tags) + diagnostic phrase & errno fallback
type Translator struct {
	customRules  []compiledRule
	builtinRules []compiledRule
}

var builtinTranslationByKey = func() map[string]string {
	m := make(map[string]string, 300)
	for _, e := range BuiltinDictionary() {
		m[e.Match+"|"+strings.ToLower(e.Keyword)] = e.Translation
	}
	return m
}()

// NewTranslator compiles a validated dictionary for high-speed live & batch translation.
func NewTranslator(entries []DictEntry) (*Translator, error) {
	norm, err := ValidateDictionary(entries)
	if err != nil {
		return nil, err
	}
	var customRules []compiledRule
	var builtinRules []compiledRule
	for _, e := range norm {
		cr := compiledRule{
			entry: e,
			kwLow: strings.ToLower(e.Keyword),
		}
		if e.Match == MatchRegex {
			re, rErr := regexp.Compile(e.Keyword)
			if rErr != nil {
				return nil, rErr
			}
			cr.re = re
		}
		key := e.Match + "|" + cr.kwLow
		builtinTrans, isBuiltinKey := builtinTranslationByKey[key]
		if e.Category == "custom" || !isBuiltinKey || builtinTrans != e.Translation {
			cr.isCustom = true
			customRules = append(customRules, cr)
		} else {
			builtinRules = append(builtinRules, cr)
		}
	}
	// Prioritize longer, more specific keywords first so specific phrases beat generic ones.
	sort.SliceStable(builtinRules, func(i, j int) bool {
		return len(builtinRules[i].kwLow) > len(builtinRules[j].kwLow)
	})
	return &Translator{
		customRules:  customRules,
		builtinRules: builtinRules,
	}, nil
}

// TranslateLine parses a raw logcat line and produces a concise, human-readable Chinese translation.
func (t *Translator) TranslateLine(rawLine string) string {
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return ""
	}
	pl := ParseLogcatLine(0, trimmed)
	return t.TranslateParsed(pl)
}

// TranslateParsed translates an already-parsed logcat line using the 3-layer engine.
// Returns "" if the line has no recognizable structure, keyword, module, or diagnostic phrase.
func (t *Translator) TranslateParsed(p ParsedLine) string {
	msg := strings.TrimSpace(p.Message)
	raw := strings.TrimSpace(p.Raw)
	if msg == "" && raw == "" {
		return ""
	}
	if raw == "" {
		raw = msg
	}
	if msg == "" {
		msg = raw
	}

	tagMod := lookupTagModule(p.Tag)

	// Collect any user custom dictionary matches first (always respected!)
	customNotes := t.matchRules(t.customRules, raw, 2)

	// Layer 1: Structured sentence-level templates
	if sent := matchSentenceTemplate(p.Tag, msg, raw); sent != "" {
		res := sent
		if tagMod != "" && !strings.HasPrefix(res, "【") && !strings.Contains(res, tagMod) {
			res = fmt.Sprintf("【%s】%s", tagMod, res)
		}
		if len(customNotes) > 0 {
			res += " · " + strings.Join(customNotes, "；")
		}
		return res
	}

	// Layer 2: Dictionary matching (custom + builtin) + extracted diagnostic phrases
	builtinNotes := t.matchRules(t.builtinRules, raw, 2)
	phrases := extractDiagnosticPhrases(msg)

	if len(customNotes) > 0 || len(builtinNotes) > 0 {
		parts := make([]string, 0, 4)
		parts = append(parts, customNotes...)
		for _, bn := range builtinNotes {
			if !containsString(parts, bn) {
				parts = append(parts, bn)
			}
		}
		// Append concise action/errno phrase if it adds new meaning not already covered by the dict note
		if len(phrases) > 0 {
			joinedExisting := strings.Join(parts, " ")
			var extra []string
			for _, ph := range phrases {
				if !strings.Contains(joinedExisting, ph) && len(extra) < 2 {
					extra = append(extra, ph)
				}
			}
			if len(extra) > 0 {
				parts = append(parts, strings.Join(extra, " / "))
			}
		}
		body := strings.Join(parts, "；")
		if tagMod != "" && !strings.Contains(body, tagMod) {
			return fmt.Sprintf("【%s】%s", tagMod, body)
		}
		return body
	}

	// Layer 3: Tag module + diagnostic phrase / level semantics fallback
	if len(phrases) > 0 {
		phraseStr := strings.Join(phrases, "，")
		if tagMod != "" {
			return fmt.Sprintf("【%s】%s", tagMod, phraseStr)
		}
		return phraseStr
	}

	if tagMod != "" {
		// Recognized Android/Vendor/Kernel tag with general operational message
		if isStackTraceLine(msg) {
			return fmt.Sprintf("【%s】调用栈追踪明细", tagMod)
		}
		switch p.LogcatLevel {
		case "E", "F", "A":
			return fmt.Sprintf("【%s】错误或异常上报", tagMod)
		case "W":
			return fmt.Sprintf("【%s】警告日志", tagMod)
		case "D", "V":
			return fmt.Sprintf("【%s】调试运行状态", tagMod)
		default:
			return fmt.Sprintf("【%s】系统运行日志", tagMod)
		}
	}

	if isStackTraceLine(msg) {
		return "Java/原生异常调用栈明细"
	}

	return ""
}

// AnnotateLine returns the original raw log line verbatim plus inline Chinese translation notes.
func (t *Translator) AnnotateLine(rawLine string) (annotated string, matchedCount int) {
	if t == nil || strings.TrimSpace(rawLine) == "" {
		return rawLine, 0
	}
	pl := ParseLogcatLine(0, rawLine)
	zh := t.TranslateParsed(pl)
	if zh == "" {
		return rawLine, 0
	}
	return rawLine + "  // 译: " + zh, 1
}

func (t *Translator) matchRules(rules []compiledRule, raw string, limit int) []string {
	if len(rules) == 0 {
		return nil
	}
	low := strings.ToLower(raw)
	var out []string
	for _, r := range rules {
		hit := false
		if r.re != nil {
			hit = r.re.MatchString(raw)
		} else {
			hit = strings.Contains(low, r.kwLow)
		}
		if hit {
			if !containsString(out, r.entry.Translation) {
				out = append(out, r.entry.Translation)
				if len(out) >= limit {
					break
				}
			}
		}
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func isStackTraceLine(msg string) bool {
	trimmed := strings.TrimSpace(msg)
	if strings.HasPrefix(trimmed, "at ") && strings.Contains(trimmed, "(") && strings.Contains(trimmed, ")") {
		return true
	}
	if strings.HasPrefix(trimmed, "#") && strings.Contains(trimmed, " pc ") {
		return true
	}
	return false
}

// ==================== Layer 1: Structured Sentence Templates ====================

type sentenceTemplate struct {
	re     *regexp.Regexp
	render func(m []string) string
}

var (
	reBeginningOf        = regexp.MustCompile(`(?i)^-{3,}\s*beginning of\s+(\S+)`)
	reAVCDeniedFull      = regexp.MustCompile(`avc:\s*denied\s*\{\s*([^}]+?)\s*\}.*?scontext=([^\s]+).*?tcontext=([^\s]+).*?tclass=([^\s]+)`)
	reAVCDeniedShort     = regexp.MustCompile(`avc:\s*denied\s*\{\s*([^}]+?)\s*\}`)
	reFatalException     = regexp.MustCompile(`FATAL EXCEPTION:\s*(\S+)`)
	reFatalSignalFull    = regexp.MustCompile(`Fatal signal\s+(\d+)\s+\(([^)]+)\).*?in tid\s+(\d+)\s+\(([^)]+)\)`)
	reFatalSignalShort   = regexp.MustCompile(`Fatal signal\s+(\d+)\s+\(([^)]+)\)`)
	reAbortMessage       = regexp.MustCompile(`Abort message:\s*'(.+)'`)
	reANRIn              = regexp.MustCompile(`ANR in\s+([^\s(]+)(?:\s*\(([^)]+)\))?`)
	reSkippedFrames      = regexp.MustCompile(`Skipped\s+(\d+)\s+frames!`)
	reStartActivity      = regexp.MustCompile(`START\s+u(\d+)\s+\{([^}]+)\}`)
	reStartProc          = regexp.MustCompile(`Start proc\s+(\d+):([^/\s]+)/\S+\s+for\s+(.+)`)
	reProcessDied        = regexp.MustCompile(`Process\s+([^\s(]+)\s+\(pid\s+(\d+)\)\s+has died(?::\s*(.*))?`)
	reKillingProc        = regexp.MustCompile(`Killing\s+(\d+):([^/\s]+)/\S+.*?:\s*(.+)`)
	reDisplayed          = regexp.MustCompile(`Displayed\s+([^:]+):\s*\+([^\s(]+)`)
	reForceStopping      = regexp.MustCompile(`Force stopping\s+([^\s]+).*?(?:from pid\s+(\d+))?`)
	reRestartService     = regexp.MustCompile(`Scheduling restart of crashed service\s+([^\s]+)\s+in\s+(\d+)ms`)
	reUnableStartComp    = regexp.MustCompile(`Unable to start\s+(activity|service|receiver)\s+([^:]+):\s*(.+)`)
	rePermissionDenial   = regexp.MustCompile(`Permission Denial:\s*(.+)`)
	reDlopenMissingLib   = regexp.MustCompile(`dlopen failed:\s*library\s+"([^"]+)"\s+not found`)
	reDlopenMissingSym   = regexp.MustCompile(`dlopen failed:\s*cannot locate symbol\s+"([^"]+)"\s+referenced by\s+"([^"]+)"`)
	reCannotLinkExec     = regexp.MustCompile(`CANNOT LINK EXECUTABLE\s+"([^"]+)":\s*(.+)`)
	reFailedMount        = regexp.MustCompile(`(?i)(?:Failed|Unable) to mount\s+([^\s]+)(?:\s+on\s+([^\s:]+))?(?::\s*(.*))?`)
	reServiceExited      = regexp.MustCompile(`Service\s+'([^']+)'\s+\(pid\s+(\d+)\)\s+exited with status\s+(\d+)`)
	reServiceStarting    = regexp.MustCompile(`Starting service\s+'([^']+)'`)
	reServiceStopped     = regexp.MustCompile(`Service\s+'([^']+)'\s+\(pid\s+(\d+)\)\s+(?:killed|stopped|received signal\s+\d+)`)
	reInitCommandFailed  = regexp.MustCompile(`Command\s+'([^']+)'\s+action=([^\s]+).*?failed:\s*(.+)`)
	reSetPropFailed      = regexp.MustCompile(`Unable to set property\s+"([^"]+)"\s+to\s+"([^"]+)":\s*(.+)`)
	reWaitPropTook       = regexp.MustCompile(`Wait for property\s+'([^']+)'\s+took\s+([\d.]+)s`)
	reGCStats            = regexp.MustCompile(`(Background|Explicit|Alloc|Concurrent).*?GC.*?freed\s+([^\s,]+).*?(\d+%)\s*free,\s*([^,\s]+)`)
	reGoingToSleep       = regexp.MustCompile(`Going to sleep due to\s+([^\s(]+)`)
	reWakingUp           = regexp.MustCompile(`Waking up from\s+([^\s(]+)(?:\s*\(([^)]+)\))?`)
	reLmkdKill           = regexp.MustCompile(`Kill\s+'([^']+)'\s+\((\d+)\).*?to free\s+(\S+)`)
	reSlowLooper         = regexp.MustCompile(`Slow\s+(dispatch|delivery|looper).*?(\d+)ms`)
	reHiddenAPI          = regexp.MustCompile(`Accessing hidden\s+(method|field)\s+([^\s(]+)`)
	reJavaException      = regexp.MustCompile(`([A-Za-z0-9_$.]*(?:Exception|Error)):\s*(.+)`)
	reGenericActionFail  = regexp.MustCompile(`(?i)\b(?:Failed to|Cannot|Unable to)\s+(open|load|read|write|start|stop|bind|connect|create|find|resolve|allocate|initialize|init|parse|verify|mount|umount|remove|delete|rename|stat|access|set|get|register|unregister|enable|disable|send|receive|sync|flush|decode|encode|render|compile|install|uninstall|instantiate|obtain|query)\s+(.+)`)
	reBatteryStatus      = regexp.MustCompile(`(?i)\bbattery\b.*?level[=:]\s*(\d+)`)
	reWifiState          = regexp.MustCompile(`(?i)(?:Wifi|WLAN).*?(connected|disconnected|associating|scanning|enabled|disabled)`)
	reAudioFocus         = regexp.MustCompile(`(?i)(requestAudioFocus|abandonAudioFocus).*?(?:from\s+|uid\s+|for\s+)?([^\s,]+)?`)
	reSurfaceCreate      = regexp.MustCompile(`(?i)(createSurface|destroySurface|removeSurface|relayoutWindow)\s*[:(]?\s*([^\s,)]*)`)
	reBinderTxFail       = regexp.MustCompile(`(?i)Binder transaction fail.*?(?:code[=:]\s*(-?\d+))?`)
	reBootProgress       = regexp.MustCompile(`boot_progress_([a-z0-9_]+):\s*(\d+)`)
	reCmpExtract         = regexp.MustCompile(`cmp=([^\s}]+)`)
	reActExtract         = regexp.MustCompile(`act=([^\s}]+)`)
)

var verbZhMap = map[string]string{
	"open": "打开", "load": "加载", "read": "读取", "write": "写入",
	"start": "启动", "stop": "停止", "bind": "绑定", "connect": "连接",
	"create": "创建", "find": "查找", "resolve": "解析", "allocate": "分配",
	"initialize": "初始化", "init": "初始化", "parse": "解析", "verify": "校验",
	"mount": "挂载", "umount": "卸载", "remove": "移除", "delete": "删除",
	"rename": "重命名", "stat": "获取状态", "access": "访问", "set": "设置",
	"get": "获取", "register": "注册", "unregister": "注销", "enable": "启用",
	"disable": "禁用", "send": "发送", "receive": "接收", "sync": "同步",
	"flush": "刷盘/刷新", "decode": "解码", "encode": "编码", "render": "渲染",
	"compile": "编译", "install": "安装", "uninstall": "卸载", "instantiate": "实例化",
	"obtain": "获取", "query": "查询",
}

var exceptionZhMap = map[string]string{
	"NullPointerException":         "空指针异常",
	"ClassNotFoundException":       "找不到类异常",
	"NoClassDefFoundError":         "类定义缺失错误",
	"NoSuchMethodError":            "找不到方法错误",
	"NoSuchFieldError":             "找不到字段错误",
	"UnsatisfiedLinkError":         "原生 SO 动态库加载失败",
	"SecurityException":            "安全权限异常",
	"IllegalStateException":        "非法状态异常",
	"IllegalArgumentException":     "非法参数异常",
	"IndexOutOfBoundsException":    "索引越界异常",
	"ArrayIndexOutOfBoundsException": "数组索引越界异常",
	"NumberFormatException":        "数字格式解析异常",
	"RuntimeException":             "运行时异常",
	"IOException":                  "I/O 读写异常",
	"FileNotFoundException":        "文件不存在异常",
	"SQLiteException":              "SQLite 数据库异常",
	"RemoteException":              "跨进程调用异常",
	"DeadObjectException":          "远端进程已终止",
	"TransactionTooLargeException": "Binder 数据超限",
	"TimeoutException":             "等待超时异常",
	"OutOfMemoryError":             "内存溢出（OOM）",
	"StackOverflowError":           "调用栈溢出",
	"BadTokenException":            "窗口令牌失效异常",
	"SocketTimeoutException":       "网络读写超时",
	"UnknownHostException":         "域名解析失败",
	"ConnectException":             "网络连接被拒绝",
	"SSLException":                 "TLS/SSL 安全连接异常",
	"VerifyError":                  "字节码校验失败",
}

var sentenceTemplates = []sentenceTemplate{
	{
		re: reBeginningOf,
		render: func(m []string) string {
			bufMap := map[string]string{
				"main": "主日志缓冲区 (main)", "system": "系统框架缓冲区 (system)",
				"crash": "崩溃日志缓冲区 (crash)", "events": "事件打点缓冲区 (events)",
				"radio": "基带通信缓冲区 (radio)", "kernel": "内核日志缓冲区 (kernel)",
			}
			label := bufMap[strings.ToLower(m[1])]
			if label == "" {
				label = m[1]
			}
			return "—— 日志缓冲区起点：" + label + " ——"
		},
	},
	{
		re: reAVCDeniedFull,
		render: func(m []string) string {
			return fmt.Sprintf("SELinux 拦截：拒绝 {%s} 权限（主体 %s → 目标 %s，类别 %s）", m[1], shortSEContext(m[2]), shortSEContext(m[3]), m[4])
		},
	},
	{
		re: reAVCDeniedShort,
		render: func(m []string) string {
			return fmt.Sprintf("SELinux 强制访问控制拦截：拒绝 {%s} 权限（请检查 file_contexts 标签与策略）", m[1])
		},
	},
	{
		re: reFatalException,
		render: func(m []string) string {
			return fmt.Sprintf("Java 致命未捕获异常（崩溃线程：%s）", m[1])
		},
	},
	{
		re: reFatalSignalFull,
		render: func(m []string) string {
			return fmt.Sprintf("原生层致命崩溃：信号 %s（%s），线程 %s（TID %s）", m[1], m[2], m[4], m[3])
		},
	},
	{
		re: reFatalSignalShort,
		render: func(m []string) string {
			return fmt.Sprintf("原生层致命崩溃：信号 %s（%s）", m[1], m[2])
		},
	},
	{
		re: reAbortMessage,
		render: func(m []string) string {
			return "原生层崩溃中止原因：" + translateInlineTerms(trimSnippet(m[1], 100))
		},
	},
	{
		re: reANRIn,
		render: func(m []string) string {
			if m[2] != "" {
				return fmt.Sprintf("应用无响应（ANR）：%s（组件 %s）", m[1], m[2])
			}
			return fmt.Sprintf("应用无响应（ANR）：%s", m[1])
		},
	},
	{
		re: reSkippedFrames,
		render: func(m []string) string {
			return fmt.Sprintf("主线程丢帧 %s 帧（UI 渲染卡顿，主线程耗时过重）", m[1])
		},
	},
	{
		re: reStartActivity,
		render: func(m []string) string {
			body := m[2]
			cmp := ""
			act := ""
			if cm := reCmpExtract.FindStringSubmatch(body); len(cm) == 2 {
				cmp = cm[1]
			}
			if am := reActExtract.FindStringSubmatch(body); len(am) == 2 {
				act = am[1]
			}
			if cmp != "" {
				return fmt.Sprintf("启动页面/组件：%s（用户 u%s）", cmp, m[1])
			}
			if act != "" {
				return fmt.Sprintf("发起隐式意图跳转：%s（用户 u%s）", act, m[1])
			}
			return fmt.Sprintf("启动新活动页面（用户 u%s）", m[1])
		},
	},
	{
		re: reStartProc,
		render: func(m []string) string {
			return fmt.Sprintf("启动应用/系统进程：%s（PID %s，触发原因：%s）", m[2], m[1], trimSnippet(m[3], 60))
		},
	},
	{
		re: reProcessDied,
		render: func(m []string) string {
			if strings.TrimSpace(m[3]) != "" {
				return fmt.Sprintf("进程已终止：%s（PID %s，%s）", m[1], m[2], trimSnippet(m[3], 50))
			}
			return fmt.Sprintf("进程已终止：%s（PID %s）", m[1], m[2])
		},
	},
	{
		re: reKillingProc,
		render: func(m []string) string {
			return fmt.Sprintf("系统终止进程：%s（PID %s，原因：%s）", m[2], m[1], translateInlineTerms(trimSnippet(m[3], 60)))
		},
	},
	{
		re: reDisplayed,
		render: func(m []string) string {
			return fmt.Sprintf("页面首次渲染显示完成：%s（启动耗时 %s）", m[1], m[2])
		},
	},
	{
		re: reForceStopping,
		render: func(m []string) string {
			if m[2] != "" {
				return fmt.Sprintf("强制停止应用：%s（调用方 PID %s）", m[1], m[2])
			}
			return fmt.Sprintf("强制停止应用：%s", m[1])
		},
	},
	{
		re: reRestartService,
		render: func(m []string) string {
			return fmt.Sprintf("已崩溃的服务排程重启：%s（将在 %s ms 后重启）", m[1], m[2])
		},
	},
	{
		re: reUnableStartComp,
		render: func(m []string) string {
			compZh := map[string]string{"activity": "页面(Activity)", "service": "服务(Service)", "receiver": "广播接收器"}[strings.ToLower(m[1])]
			return fmt.Sprintf("无法启动%s %s：%s", compZh, trimSnippet(m[2], 60), translateInlineTerms(trimSnippet(m[3], 80)))
		},
	},
	{
		re: rePermissionDenial,
		render: func(m []string) string {
			return "系统权限被拒绝：" + translateInlineTerms(trimSnippet(m[1], 90))
		},
	},
	{
		re: reDlopenMissingLib,
		render: func(m []string) string {
			return fmt.Sprintf("原生动态库加载失败：找不到依赖库 %s", m[1])
		},
	},
	{
		re: reDlopenMissingSym,
		render: func(m []string) string {
			return fmt.Sprintf("动态库符号解析失败：找不到符号 %s（被 %s 引用）", m[1], m[2])
		},
	},
	{
		re: reCannotLinkExec,
		render: func(m []string) string {
			return fmt.Sprintf("可执行程序链接失败（%s）：%s", m[1], translateInlineTerms(trimSnippet(m[2], 80)))
		},
	},
	{
		re: reFailedMount,
		render: func(m []string) string {
			target := m[1]
			if m[2] != "" {
				target = m[1] + " → " + m[2]
			}
			if strings.TrimSpace(m[3]) != "" {
				return fmt.Sprintf("分区挂载失败：%s（原因：%s）", target, translateInlineTerms(trimSnippet(m[3], 60)))
			}
			return fmt.Sprintf("分区挂载失败：%s", target)
		},
	},
	{
		re: reServiceExited,
		render: func(m []string) string {
			return fmt.Sprintf("系统服务 '%s'（PID %s）已退出（退出码 %s）", m[1], m[2], m[3])
		},
	},
	{
		re: reServiceStarting,
		render: func(m []string) string {
			return fmt.Sprintf("Init 正在启动系统服务 '%s'", m[1])
		},
	},
	{
		re: reServiceStopped,
		render: func(m []string) string {
			return fmt.Sprintf("系统服务 '%s'（PID %s）被停止或终止", m[1], m[2])
		},
	},
	{
		re: reInitCommandFailed,
		render: func(m []string) string {
			return fmt.Sprintf("Init 脚本命令 '%s'（阶段 %s）执行失败：%s", m[1], m[2], translateInlineTerms(trimSnippet(m[3], 70)))
		},
	},
	{
		re: reSetPropFailed,
		render: func(m []string) string {
			return fmt.Sprintf("设置系统属性失败：%s=%s（%s）", m[1], m[2], translateInlineTerms(trimSnippet(m[3], 60)))
		},
	},
	{
		re: reWaitPropTook,
		render: func(m []string) string {
			return fmt.Sprintf("等待系统属性 '%s' 就绪，耗时 %s 秒", m[1], m[2])
		},
	},
	{
		re: reGCStats,
		render: func(m []string) string {
			kindZh := map[string]string{
				"Background": "后台并发", "Explicit": "主动触发", "Alloc": "内存分配压力", "Concurrent": "并发",
			}[m[1]]
			return fmt.Sprintf("ART %s垃圾回收（GC）：释放 %s，当前堆可用 %s（%s）", kindZh, m[2], m[3], m[4])
		},
	},
	{
		re: reGoingToSleep,
		render: func(m []string) string {
			return fmt.Sprintf("设备进入休眠状态（触发原因：%s）", m[1])
		},
	},
	{
		re: reWakingUp,
		render: func(m []string) string {
			if m[2] != "" {
				return fmt.Sprintf("设备从 %s 唤醒（原因：%s）", m[1], m[2])
			}
			return fmt.Sprintf("设备从 %s 唤醒", m[1])
		},
	},
	{
		re: reLmkdKill,
		render: func(m []string) string {
			return fmt.Sprintf("低内存杀手（LMKD）终止进程 '%s'（PID %s），释放内存 %s", m[1], m[2], m[3])
		},
	},
	{
		re: reSlowLooper,
		render: func(m []string) string {
			return fmt.Sprintf("主线程消息队列调度缓慢（%s 耗时 %s ms，易造成界面掉帧）", m[1], m[2])
		},
	},
	{
		re: reHiddenAPI,
		render: func(m []string) string {
			kind := "方法"
			if m[1] == "field" {
				kind = "字段"
			}
			return fmt.Sprintf("访问受限非 SDK 隐藏%s：%s", kind, trimSnippet(m[2], 70))
		},
	},
	{
		re: reBootProgress,
		render: func(m []string) string {
			return fmt.Sprintf("开机阶段打点：%s（开机累计耗时 %s ms）", m[1], m[2])
		},
	},
	{
		re: reBinderTxFail,
		render: func(m []string) string {
			if m[1] != "" {
				return fmt.Sprintf("Binder 跨进程通信事务失败（错误码 %s）", m[1])
			}
			return "Binder 跨进程通信事务失败"
		},
	},
	{
		re: reJavaException,
		render: func(m []string) string {
			shortName := m[1]
			if idx := strings.LastIndex(shortName, "."); idx >= 0 {
				shortName = shortName[idx+1:]
			}
			zh := exceptionZhMap[shortName]
			if zh == "" {
				zh = "Java/系统异常"
			}
			return fmt.Sprintf("%s（%s）：%s", zh, shortName, translateInlineTerms(trimSnippet(m[2], 90)))
		},
	},
	{
		re: reGenericActionFail,
		render: func(m []string) string {
			verb := verbZhMap[strings.ToLower(m[1])]
			if verb == "" {
				verb = m[1]
			}
			return fmt.Sprintf("无法%s：%s", verb, translateInlineTerms(trimSnippet(m[2], 85)))
		},
	},
	{
		re: reBatteryStatus,
		render: func(m []string) string {
			return fmt.Sprintf("电池状态更新：当前电量 %s%%", m[1])
		},
	},
	{
		re: reWifiState,
		render: func(m []string) string {
			stMap := map[string]string{
				"connected": "已连接", "disconnected": "已断开", "associating": "正在关联热点",
				"scanning": "正在扫描周边网络", "enabled": "已开启", "disabled": "已关闭",
			}
			return "Wi-Fi 状态变更：" + stMap[strings.ToLower(m[1])]
		},
	},
	{
		re: reAudioFocus,
		render: func(m []string) string {
			act := "请求音频焦点"
			if strings.EqualFold(m[1], "abandonAudioFocus") {
				act = "释放音频焦点"
			}
			if m[2] != "" {
				return fmt.Sprintf("%s（对象：%s）", act, trimSnippet(m[2], 50))
			}
			return act
		},
	},
	{
		re: reSurfaceCreate,
		render: func(m []string) string {
			opMap := map[string]string{
				"createsurface":  "创建绘制图层 Surface",
				"destroysurface": "销毁绘制图层 Surface",
				"removesurface":  "移除绘制图层 Surface",
				"relayoutwindow": "重新测量并布局窗口",
			}
			op := opMap[strings.ToLower(m[1])]
			if m[2] != "" {
				return fmt.Sprintf("%s（%s）", op, trimSnippet(m[2], 50))
			}
			return op
		},
	},
}

func matchSentenceTemplate(_ string, msg, raw string) string {
	for _, st := range sentenceTemplates {
		if m := st.re.FindStringSubmatch(msg); len(m) > 0 {
			return st.render(m)
		}
		if raw != msg {
			if m := st.re.FindStringSubmatch(raw); len(m) > 0 {
				return st.render(m)
			}
		}
	}
	return ""
}

func shortSEContext(ctx string) string {
	// e.g. u:r:system_server:s0 -> system_server
	parts := strings.Split(ctx, ":")
	if len(parts) >= 3 && parts[2] != "" {
		return parts[2]
	}
	return ctx
}

func trimSnippet(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

var inlineErrnoReplacements = [][2]string{
	{"Permission denied", "权限被拒绝"},
	{"No such file or directory", "文件或目录不存在"},
	{"Read-only file system", "只读文件系统"},
	{"No space left on device", "磁盘空间不足"},
	{"Device or resource busy", "设备或资源正忙"},
	{"Invalid argument", "无效参数"},
	{"Input/output error", "I/O 读写错误"},
	{"Operation not permitted", "操作不被允许"},
	{"Connection refused", "连接被拒绝"},
	{"Connection timed out", "连接超时"},
	{"Broken pipe", "管道已断开"},
	{"Too many open files", "打开文件数超限"},
	{"File exists", "文件已存在"},
	{"Not a directory", "不是目录"},
	{"Is a directory", "目标是目录"},
	{"Out of memory", "内存不足"},
}

func translateInlineTerms(s string) string {
	out := s
	for _, pair := range inlineErrnoReplacements {
		if strings.Contains(out, pair[0]) {
			out = strings.ReplaceAll(out, pair[0], pair[1])
		}
	}
	return out
}

// ==================== Layer 3: Android / Kernel / Vendor Tag Module Map ====================

var exactTagModules = map[string]string{
	"activitymanager":             "活动管理",
	"activitytaskmanager":         "任务栈管理",
	"windowmanager":               "窗口管理",
	"packagemanager":              "应用包管理",
	"surfaceflinger":              "显示合成",
	"choreographer":               "UI帧调度",
	"openglrenderer":              "HWUI硬件渲染",
	"hwui":                        "HWUI硬件渲染",
	"blastbufferqueue":            "图形缓冲队列",
	"bufferqueue":                 "图形缓冲队列",
	"viewrootimpl":                "窗口视图根",
	"inputdispatcher":             "触控/按键分发",
	"inputreader":                 "触控输入读取",
	"inputtransport":              "输入通道传输",
	"inputmethodmanager":          "输入法管理",
	"inputmethodmanagerservice":   "输入法服务",
	"insetscontroller":            "窗口安全区控制",
	"windowonbackdispatcher":      "返回手势分发",
	"displaymanager":              "屏幕显示管理",
	"displaymanagerservice":       "屏幕显示服务",
	"displaypowercontroller":      "屏幕亮灭与亮度",
	"powermanagerservice":         "电源管理",
	"batteryservice":              "电池监控",
	"batterystats":                "耗电统计",
	"healthd":                     "电池健康守护",
	"deviceidlecontroller":        "Doze打盹省电",
	"thermalservice":              "温控服务",
	"thermalmanager":              "温控管理",
	"connectivityservice":         "网络连接管理",
	"connectivitymanager":         "网络连接管理",
	"networkagent":                "网络代理",
	"wifiservice":                 "Wi-Fi服务",
	"wifimanager":                 "Wi-Fi管理",
	"wificlientmodeimpl":          "Wi-Fi客户端",
	"wpa_supplicant":              "Wi-Fi认证守护",
	"hostapd":                     "Wi-Fi热点守护",
	"netd":                        "网络底层守护",
	"dnsresolver":                 "DNS域名解析",
	"telephony":                   "蜂窝通信框架",
	"rilj":                        "基带通信(RIL)",
	"ril":                         "基带通信(RIL)",
	"rild":                        "基带守护(RILD)",
	"carrierconfig":               "运营商配置",
	"bluetooth":                   "蓝牙服务",
	"bt_stack":                    "蓝牙协议栈",
	"bt_btif":                     "蓝牙接口层",
	"nfcservice":                  "NFC服务",
	"locationmanager":             "定位服务",
	"locationmanagerservice":      "定位服务",
	"gnsslocationprovider":        "卫星定位(GNSS)",
	"audioflinger":                "音频混音引擎",
	"audiopolicymanager":          "音频路由策略",
	"audiopolicyservice":          "音频策略服务",
	"audioservice":                "音频系统服务",
	"audiotrack":                  "音频播放流",
	"audiorecord":                 "麦克风录音流",
	"mediacodec":                  "音视频编解码",
	"ccodec":                      "Codec2编解码",
	"mediaplayer":                 "媒体播放器",
	"mediaplayerservice":          "媒体播放服务",
	"mediaserver":                 "多媒体守护",
	"cameraservice":               "相机守护服务",
	"cameraserver":                "相机服务进程",
	"cameramanager":               "相机管理接口",
	"camera3-device":              "Camera3管线",
	"systemserver":                "核心框架服务",
	"system_server":               "核心框架服务",
	"systemui":                    "系统界面(SystemUI)",
	"keyguard":                    "锁屏服务",
	"keyguardviewmediator":        "锁屏控制器",
	"biometricservice":            "生物识别服务",
	"fingerprintservice":          "指纹识别服务",
	"faceservice":                 "人脸识别服务",
	"statusbar":                   "状态栏",
	"notificationservice":         "通知管理服务",
	"notificationmanagerservice":  "通知管理服务",
	"androidruntime":              "Android运行时",
	"art":                         "ART虚拟机",
	"dalvikvm":                    "ART/Dalvik虚拟机",
	"dex2oat":                     "ART预编译(dex2oat)",
	"zygote":                      "Zygote孵化器",
	"zygote64":                    "Zygote64孵化器",
	"init":                        "Init引导进程",
	"fs_mgr":                      "分区挂载管理",
	"vold":                        "存储卷/加密守护",
	"storagemanagerservice":       "存储管理服务",
	"mediaprovider":               "媒体库存储",
	"apexd":                       "APEX模块守护",
	"update_engine":               "A/B系统更新引擎",
	"snapuserd":                   "虚拟A/B快照守护",
	"bootanimation":               "开机动画",
	"auditd":                      "SELinux审计守护",
	"selinux":                     "SELinux策略",
	"lmkd":                        "低内存杀手(LMKD)",
	"servicemanager":              "Binder服务注册中心",
	"hwservicemanager":            "HIDL硬件服务管理",
	"vndservicemanager":           "Vendor服务管理",
	"binder":                      "Binder跨进程通信",
	"ipcthreadstate":              "Binder通信线程",
	"settingsprovider":            "系统设置存储",
	"usermanager":                 "多用户管理",
	"accountmanager":              "账户管理",
	"locksettingsservice":         "锁屏凭据服务",
	"keystore":                    "密钥库服务",
	"keystore2":                   "密钥库2服务",
	"gatekeeper":                  "锁屏哈希验证",
	"sensorservice":               "传感器服务",
	"vibratorservice":             "马达震动服务",
	"usbdevicemanager":            "USB模式管理",
	"usbportmanager":              "USB端口管理",
	"adbd":                        "ADB调试守护",
	"logd":                        "日志守护进程",
	"installd":                    "应用安装守护",
	"ueventd":                     "硬件节点热插拔",
	"tombstoned":                  "崩溃墓碑守护",
	"debug":                       "原生崩溃转储",
	"watchdog":                    "系统看门狗",
	"dropboxmanagerservice":       "崩溃诊断归档",
	"jobscheduler":                "后台任务调度",
	"alarmmanager":                "定时唤醒服务",
	"appops":                      "隐私权限控制",
	"broadcastqueue":              "广播分发队列",
	"contentservice":              "内容同步服务",
	"usagestatsservice":           "应用使用统计",
	"strictmode":                  "严苛模式检测",
	"kernel":                      "Linux内核",
	"magisk":                      "Magisk框架",
	"magiskd":                     "Magisk守护",
	"zygisk":                      "Zygisk框架",
	"kernelsu":                    "KernelSU框架",
	"lsposed":                     "LSPosed框架",
	"hwcomposer":                  "硬件图层合成(HWC)",
	"gralloc":                     "显存分配(Gralloc)",
	"powerkeeper":                 "小米省电温控",
	"joyose":                      "小米游戏调度",
	"adreno":                      "高通Adreno GPU",
	"egl_emulation":               "EGL图形模拟",
	"chromium":                    "WebView/Chromium内核",
	"webview":                     "系统WebView",
	"gms":                         "Google移动服务(GMS)",
	"chimera":                     "GMS动态模块",
}

var prefixTagModules = [][2]string{
	{"activity", "活动管理"},
	{"window", "窗口管理"},
	{"surface", "显示合成"},
	{"display", "屏幕显示"},
	{"input", "触控与输入"},
	{"wifi", "Wi-Fi服务"},
	{"wlan", "Wi-Fi驱动"},
	{"net", "网络服务"},
	{"ril", "基带通信"},
	{"telephony", "蜂窝通信"},
	{"ims", "VoLTE/IMS通信"},
	{"bt_", "蓝牙协议栈"},
	{"bluetooth", "蓝牙服务"},
	{"audio", "音频服务"},
	{"media", "多媒体服务"},
	{"camera", "相机服务"},
	{"sensor", "传感器服务"},
	{"power", "电源管理"},
	{"battery", "电池服务"},
	{"thermal", "温控系统"},
	{"keyguard", "锁屏服务"},
	{"biometric", "生物识别"},
	{"fingerprint", "指纹识别"},
	{"systemui", "系统界面"},
	{"package", "应用包管理"},
	{"storage", "存储管理"},
	{"usb", "USB管理"},
	{"nfc", "NFC服务"},
	{"gps", "GPS定位"},
	{"gnss", "卫星定位"},
	{"location", "定位服务"},
	{"miui", "MIUI/澎湃系统"},
	{"xiaomi", "小米系统服务"},
	{"oplus", "OPPO/ColorOS服务"},
	{"samsung", "三星OneUI服务"},
	{"sec_", "三星安全组件"},
	{"huawei", "华为系统服务"},
	{"qti", "高通底层组件"},
	{"qcom", "高通底层组件"},
	{"qc_", "高通底层组件"},
	{"mtk", "联发科底层组件"},
	{"vendor.", "Vendor硬件抽象层"},
	{"android.hardware.", "Android硬件抽象层(HAL)"},
	{"hwc", "硬件图层合成"},
	{"gralloc", "显存分配"},
	{"codec", "视频编解码"},
	{"omx", "OMX编解码"},
	{"drm", "DRM数字版权"},
	{"keystore", "密钥库服务"},
	{"keymint", "硬件密钥服务"},
	{"keymaster", "硬件密钥服务"},
	{"avb", "AVB启动校验"},
	{"verity", "dm-verity校验"},
	{"selinux", "SELinux安全策略"},
	{"zygote", "Zygote孵化器"},
	{"dex", "ART字节码编译"},
	{"art", "ART虚拟机"},
}

func lookupTagModule(tag string) string {
	low := strings.ToLower(strings.TrimSpace(tag))
	if low == "" || low == "logcat" {
		return ""
	}
	if mod, ok := exactTagModules[low]; ok {
		return mod
	}
	for _, pref := range prefixTagModules {
		if strings.HasPrefix(low, pref[0]) {
			return pref[1]
		}
	}
	return ""
}

// ==================== Layer 3: Diagnostic Phrase / Action / Errno Extractor ====================

type phraseEntry struct {
	needle string
	zh     string
}

// Ordered from most specific/diagnostic to general operational phrases.
var diagnosticPhrases = []phraseEntry{
	// Specific failures & errors
	{"permission denied", "权限被拒绝"},
	{"access denied", "访问被拒绝"},
	{"not found", "未找到目标"},
	{"does not exist", "目标不存在"},
	{"no such file", "文件不存在"},
	{"no space left", "存储空间不足"},
	{"read-only file system", "只读文件系统"},
	{"timed out", "操作超时"},
	{"timeout", "超时"},
	{"connection refused", "连接被拒绝"},
	{"connection reset", "连接被重置"},
	{"disconnected", "连接已断开"},
	{"connected", "已建立连接"},
	{"corrupt", "数据或镜像损坏"},
	{"mismatch", "校验或版本不匹配"},
	{"unsupported", "当前平台或版本不支持"},
	{"not supported", "不受支持"},
	{"out of memory", "内存不足"},
	{"low memory", "系统内存吃紧"},
	{"memory leak", "疑似内存泄漏"},
	{"deadlock", "检测到线程死锁"},
	{"crash", "发生崩溃"},
	{"failed", "执行失败"},
	{"failure", "操作失败"},
	{"error", "发生错误"},
	{"exception", "抛出异常"},
	{"denied", "请求被拒绝"},
	{"rejected", "请求被驳回"},
	{"blocked", "操作被阻塞或拦截"},
	{"invalid", "参数或状态无效"},
	{"illegal", "非法调用或状态"},
	{"missing", "缺少必要文件或配置"},
	{"null pointer", "空指针引用"},
	{"uninitialized", "尚未完成初始化"},
	{"busy", "资源或设备正忙"},
	{"overflow", "缓冲区或数值溢出"},
	{"underflow", "缓冲区下溢"},
	{"dropped", "事件或帧已丢弃"},
	{"skipped", "已跳过"},
	{"cancelled", "操作已取消"},
	{"canceled", "操作已取消"},
	{"aborted", "操作已中止"},
	{"terminated", "进程或任务已终止"},
	{"killed", "进程已被终止"},
	{"died", "进程或连接已退出"},
	{"restarting", "正在重启"},
	{"restarted", "已重新启动"},
	{"retrying", "正在重试"},
	{"retry", "重试操作"},
	{"warning", "警告提示"},

	// Lifecycle & state changes
	{"initialized", "初始化完成"},
	{"initializing", "正在初始化"},
	{"completed", "已完成"},
	{"finished", "已结束"},
	{"succeeded", "执行成功"},
	{"success", "成功"},
	{"started", "已启动"},
	{"starting", "正在启动"},
	{"stopped", "已停止"},
	{"stopping", "正在停止"},
	{"resumed", "已恢复前台运行"},
	{"paused", "已暂停"},
	{"suspended", "已挂起休眠"},
	{"destroyed", "已销毁释放"},
	{"created", "已创建"},
	{"opened", "已打开"},
	{"closed", "已关闭"},
	{"loaded", "已加载"},
	{"unloaded", "已卸载"},
	{"mounted", "已挂载"},
	{"unmounted", "已卸载挂载点"},
	{"registered", "已注册"},
	{"unregistered", "已注销"},
	{"enabled", "已启用"},
	{"disabled", "已禁用"},
	{"granted", "已授予权限"},
	{"revoked", "已回收权限"},
	{"updated", "状态或配置已更新"},
	{"changed", "状态已变更"},
	{"removed", "已移除"},
	{"deleted", "已删除"},
	{"installed", "已安装"},
	{"uninstalled", "已卸载"},
	{"charging", "正在充电"},
	{"discharging", "电池放电中"},
	{"screen on", "屏幕点亮"},
	{"screen off", "屏幕熄灭"},
	{"wake up", "设备唤醒"},
	{"waking up", "正在唤醒"},
	{"sleep", "进入休眠"},
	{"refresh rate", "屏幕刷新率调整"},
	{"brightness", "屏幕亮度调节"},
	{"thermal", "温度/温控调节"},
	{"throttl", "温控或性能限频"},
	{"focus", "窗口或音频焦点变化"},
	{"intent", "组件意图(Intent)调度"},
	{"broadcast", "系统广播事件"},
	{"permission", "权限校验"},
	{"config", "配置变更"},
	{"property", "系统属性读写"},
	{"service", "系统服务调度"},
	{"surface", "图形图层操作"},
	{"buffer", "缓冲区处理"},
	{"socket", "Socket 通信"},
	{"binder", "跨进程通信"},
	{"transaction", "事务处理"},

	// POSIX errno codes
	{"enoent", "错误 ENOENT（文件不存在）"},
	{"eacces", "错误 EACCES（权限不足）"},
	{"eperm", "错误 EPERM（操作不允许）"},
	{"ebusy", "错误 EBUSY（设备正忙）"},
	{"einval", "错误 EINVAL（无效参数）"},
	{"enospc", "错误 ENOSPC（空间不足）"},
	{"erofs", "错误 EROFS（只读文件系统）"},
	{"epipe", "错误 EPIPE（管道断开）"},
	{"etimedout", "错误 ETIMEDOUT（连接超时）"},
	{"econnrefused", "错误 ECONNREFUSED（连接被拒）"},
	{"enomem", "错误 ENOMEM（内存耗尽）"},
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

// containsPhraseWord checks whether needle appears in low on non-alphanumeric word boundaries
// (except prefix needles ending in a wildcard-like stem such as "throttl").
func containsPhraseWord(low, needle string) bool {
	start := 0
	for {
		idx := strings.Index(low[start:], needle)
		if idx < 0 {
			return false
		}
		abs := start + idx
		leftOK := abs == 0 || !isIdentByte(low[abs-1])
		end := abs + len(needle)
		rightOK := needle == "throttl" || end == len(low) || !isIdentByte(low[end])
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
	}
}

func extractDiagnosticPhrases(msg string) []string {
	low := strings.ToLower(msg)
	var hits []string
	hasDeniedPhrase := false
	for _, p := range diagnosticPhrases {
		if hasDeniedPhrase && (p.needle == "denied" || p.needle == "permission") {
			continue
		}
		if containsPhraseWord(low, p.needle) {
			if p.needle == "permission denied" || p.needle == "access denied" {
				hasDeniedPhrase = true
			}
			if !containsString(hits, p.zh) {
				hits = append(hits, p.zh)
				if len(hits) >= 3 {
					break
				}
			}
		}
	}
	return hits
}
