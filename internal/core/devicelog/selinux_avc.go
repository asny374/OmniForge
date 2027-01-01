package devicelog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// SELinuxPatchDisclaimer is displayed whenever translating avc: denied logs into rules.
	SELinuxPatchDisclaimer = "本工具仅将 avc: denied 审计日志翻译为候选 SELinux 规则，不保证补完即可开机；放行过多规则会降低系统安全策略隔离强度。所有候选规则默认不勾选，请由您自行判断并逐条勾选。"

	SELinuxCategoryCamera  = "camera_hal"
	SELinuxCategoryPerf    = "perf_hal"
	SELinuxCategoryGeneral = "general"
)

// SELinuxAllowRule represents one deduplicated SELinux allow rule generated from avc: denied logs.
type SELinuxAllowRule struct {
	ID            string   `json:"id"`
	SourceContext string   `json:"sourceContext"`
	TargetContext string   `json:"targetContext"`
	TClass        string   `json:"tclass"`
	Permissions   []string `json:"permissions"`
	HitCount      int      `json:"hitCount"`
	RuleText      string   `json:"ruleText"`
	CILRuleText   string   `json:"cilRuleText"`
	Category      string   `json:"category"`      // camera_hal | perf_hal | general
	CategoryLabel string   `json:"categoryLabel"` // 相机 HAL | 性能 / 功耗 HAL | 其他系统 / 常规
	SampleLine    string   `json:"sampleLine,omitempty"`
	RiskLevel     string   `json:"riskLevel,omitempty"` // low | medium | high
	RiskNote      string   `json:"riskNote,omitempty"`
}

// SELinuxPolicyExtract holds all extracted allow rules and a ready-to-save .te/.cil policy snippet.
type SELinuxPolicyExtract struct {
	TotalDenials int                `json:"totalDenials"`
	UniqueRules  int                `json:"uniqueRules"`
	CameraCount  int                `json:"cameraCount"`
	PerfCount    int                `json:"perfCount"`
	GeneralCount int                `json:"generalCount"`
	Rules        []SELinuxAllowRule `json:"rules"`
	PolicyText   string             `json:"policyText"`
	CILText      string             `json:"cilText"`
	Disclaimer   string             `json:"disclaimer"`
}

// PortingDiagnosticHint describes a matched high-frequency porting/bootloop pattern from logs.
type PortingDiagnosticHint struct {
	ID            string `json:"id"`
	Severity      string `json:"severity"` // error | warn | info
	Title         string `json:"title"`
	Hits          int    `json:"hits"`
	SampleLineID  uint64 `json:"sampleLineId,omitempty"`
	FilterKeyword string `json:"filterKeyword,omitempty"`
	SampleLine    string `json:"sampleLine"`
	Suggestion    string `json:"suggestion"`
}

var (
	avcDeniedRe = regexp.MustCompile(`avc:\s+denied\s+\{\s*([^}]+)\s*\}`)
	scontextRe  = regexp.MustCompile(`scontext=u:(?:r|object_r):([a-zA-Z0-9_.-]+):`)
	tcontextRe  = regexp.MustCompile(`tcontext=u:(?:object_r|r):([a-zA-Z0-9_.-]+):`)
	tclassRe    = regexp.MustCompile(`tclass=([a-zA-Z0-9_.-]+)`)
	seIdentRe   = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
)

// ClassifySELinuxRule groups a rule into camera_hal, perf_hal, or general so cross-brand
// porters can test camera and performance/power HAL policies independently.
func ClassifySELinuxRule(src, tgt, tclass, sampleLine string) (category, label string) {
	hay := strings.ToLower(src + " " + tgt + " " + tclass + " " + sampleLine)
	cameraTokens := []string{
		"camera", "cameraserver", "camx", "chi_", "mm-qcamera", "qcamera",
		"hal_camera", "vendor_camera", "oplus_camera", "mi_camera", "chromatix",
		"cam_sync", "cam_req", "isp_", "v4l-subdev", "media_device",
	}
	for _, tok := range cameraTokens {
		if strings.Contains(hay, tok) {
			return SELinuxCategoryCamera, "相机 HAL"
		}
	}
	perfTokens := []string{
		"hal_power", "hal_thermal", "vendor_perf", "qti_perf", "perf_hal", "perfservice",
		"perfd", "mtk_hal_power", "mi_thermal", "thermal-engine", "thermal_hal",
		"cpufreq", "devfreq", "gpufreq", "kgsl", "schedtune", "uclamp", "fpsgo",
		"gameopt", "horae", "orms", "hans", "powerhal", "power_hal", "perf_prop",
		"vendor_mpctl", "mpctl", "iop_hal", "energy", "boost",
	}
	for _, tok := range perfTokens {
		if strings.Contains(hay, tok) {
			return SELinuxCategoryPerf, "性能 / 功耗 HAL"
		}
	}
	// Secondary check: scontext/tcontext explicitly named *perf* or *power* or *thermal*
	ctxHay := strings.ToLower(src + " " + tgt)
	for _, tok := range []string{"perf", "power", "thermal"} {
		if strings.Contains(ctxHay, tok) {
			return SELinuxCategoryPerf, "性能 / 功耗 HAL"
		}
	}
	return SELinuxCategoryGeneral, "其他系统 / 常规"
}

// ParseAVCDeniedText parses arbitrary raw logcat / dmesg text lines into deduplicated SELinux allow rules.
func ParseAVCDeniedText(rawText string) SELinuxPolicyExtract {
	normalized := strings.ReplaceAll(rawText, "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	parsed := make([]ParsedLine, 0, len(rawLines))
	for i, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parsed = append(parsed, ParsedLine{
			ID:      uint64(i + 1),
			Raw:     trimmed,
			Message: trimmed,
		})
	}
	return ExtractSELinuxPolicy(parsed)
}

// hasAVCDenied matches both single-space ("avc: denied") and standard Android kernel double-space ("avc:  denied") audit logs.
func hasAVCDenied(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "avc:") && strings.Contains(low, "denied") && avcDeniedRe.MatchString(s)
}

// ExtractSELinuxPolicy parses all `avc: denied` lines in `lines` and merges permissions per
// (scontext, tcontext, tclass) into deduplicated SELinux `allow` rules.
func ExtractSELinuxPolicy(lines []ParsedLine) SELinuxPolicyExtract {
	type ruleKey struct {
		src, tgt, cls string
	}
	type agg struct {
		perms  map[string]bool
		hits   int
		sample string
	}
	groups := make(map[ruleKey]*agg)
	total := 0

	for _, l := range lines {
		text := l.Raw
		if text == "" {
			text = l.Message
		}
		if !hasAVCDenied(text) {
			continue
		}
		pm := avcDeniedRe.FindStringSubmatch(text)
		sm := scontextRe.FindStringSubmatch(text)
		tm := tcontextRe.FindStringSubmatch(text)
		cm := tclassRe.FindStringSubmatch(text)
		if len(pm) < 2 || len(sm) < 2 || len(tm) < 2 || len(cm) < 2 {
			continue
		}
		if !seIdentRe.MatchString(sm[1]) || !seIdentRe.MatchString(tm[1]) || !seIdentRe.MatchString(cm[1]) {
			continue
		}
		var validPerms []string
		for _, tok := range strings.Fields(pm[1]) {
			if seIdentRe.MatchString(tok) {
				validPerms = append(validPerms, tok)
			}
		}
		if len(validPerms) == 0 {
			continue
		}
		total++
		key := ruleKey{src: sm[1], tgt: tm[1], cls: cm[1]}
		g := groups[key]
		if g == nil {
			g = &agg{perms: make(map[string]bool), sample: strings.TrimSpace(text)}
			groups[key] = g
		}
		g.hits++
		for _, tok := range validPerms {
			g.perms[tok] = true
		}
	}

	keys := make([]ruleKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b ruleKey) int {
		if a.src != b.src {
			return strings.Compare(a.src, b.src)
		}
		if a.tgt != b.tgt {
			return strings.Compare(a.tgt, b.tgt)
		}
		return strings.Compare(a.cls, b.cls)
	})

	rules := make([]SELinuxAllowRule, 0, len(keys))
	var sb strings.Builder
	var cilSB strings.Builder
	if len(keys) > 0 {
		sb.WriteString("# OmniForge 自动提取的 SELinux allow 补丁规则（源自设备 avc: denied 审计日志）\n")
		sb.WriteString("# 请逐条核对后再合并，避免过度放宽敏感权限。\n\n")
		cilSB.WriteString("; OmniForge SELinux CIL 候选规则（源自 avc: denied 审计日志）\n")
		cilSB.WriteString("; 请逐条核对后再合并，避免过度放宽敏感权限。\n\n")
	}
	camCnt, perfCnt, genCnt := 0, 0, 0
	for _, k := range keys {
		g := groups[k]
		perms := make([]string, 0, len(g.perms))
		for p := range g.perms {
			perms = append(perms, p)
		}
		slices.Sort(perms)
		permExpr := perms[0]
		if len(perms) > 1 {
			permExpr = "{ " + strings.Join(perms, " ") + " }"
		}
		ruleText := fmt.Sprintf("allow %s %s:%s %s;", k.src, k.tgt, k.cls, permExpr)
		cilText := fmt.Sprintf("(allow %s %s (%s (%s)))", k.src, k.tgt, k.cls, strings.Join(perms, " "))
		cat, catLabel := ClassifySELinuxRule(k.src, k.tgt, k.cls, g.sample)
		switch cat {
		case SELinuxCategoryCamera:
			camCnt++
		case SELinuxCategoryPerf:
			perfCnt++
		default:
			genCnt++
		}
		id := fmt.Sprintf("%s|%s|%s", k.src, k.tgt, k.cls)
		rules = append(rules, SELinuxAllowRule{
			ID:            id,
			SourceContext: k.src,
			TargetContext: k.tgt,
			TClass:        k.cls,
			Permissions:   perms,
			HitCount:      g.hits,
			RuleText:      ruleText,
			CILRuleText:   cilText,
			Category:      cat,
			CategoryLabel: catLabel,
			SampleLine:    g.sample,
		})
		sb.WriteString(ruleText)
		sb.WriteByte('\n')
		cilSB.WriteString(cilText)
		cilSB.WriteByte('\n')
	}

	res := SELinuxPolicyExtract{
		TotalDenials: total,
		UniqueRules:  len(rules),
		CameraCount:  camCnt,
		PerfCount:    perfCnt,
		GeneralCount: genCnt,
		Rules:        rules,
		PolicyText:   sb.String(),
		CILText:      cilSB.String(),
		Disclaimer:   SELinuxPatchDisclaimer,
	}
	AnnotateSELinuxRisk(&res)
	return res
}

// DetectPortingDiagnostics scans log lines for high-frequency ROM porting / bootloop root causes.
func DetectPortingDiagnostics(lines []ParsedLine) []PortingDiagnosticHint {
	type rule struct {
		id         string
		severity   string
		title      string
		suggestion string
		match      func(lowTag, lowMsg string) bool
	}
	rules := []rule{
		{
			id:         "fs_mgr_mount_shared_blocks",
			severity:   "error",
			title:      "分区挂载失败 / 疑似 ext4 shared_blocks 或 EROFS 参数问题",
			suggestion: "检查 ext4 是否启用 shared_blocks（需通过 OmniForge 解包重建为非共享块 ext4）；若为 EROFS 分区，确认回打包已指定 lz4hc 压缩算法，并核对 vendor_boot fstab 挂载标志。",
			match: func(lowTag, lowMsg string) bool {
				return (lowTag == "fs_mgr" && (strings.Contains(lowMsg, "failed to mount") || strings.Contains(lowMsg, "unable to mount") || strings.Contains(lowMsg, "unclean"))) ||
					strings.Contains(lowMsg, "shared_blocks")
			},
		},
		{
			id:         "servicemanager_odm_dep",
			severity:   "error",
			title:      "ServiceManager / package_native 或 odm 属性依赖异常",
			suggestion: "super 重写或跨机型移植后常见此报错：核对 /odm/etc/build.prop 与 system/vendor 属性依赖，确认未遗漏 odm / vendor 侧服务配置与 .so 库。",
			match: func(lowTag, lowMsg string) bool {
				return strings.Contains(lowMsg, "package_native") ||
					(strings.Contains(lowTag, "servicemanager") && (strings.Contains(lowMsg, "not found") || strings.Contains(lowMsg, "could not find"))) ||
					strings.Contains(lowMsg, "/odm/etc/build.prop")
			},
		},
		{
			id:         "vintf_hal_mismatch",
			severity:   "error",
			title:      "VINTF HAL 接口版本不匹配或缺失",
			suggestion: "使用「移植看板 → VINTF 处理」对照供体与目标机 vendor/odm/etc/vintf/manifest*.xml，对齐缺失或冲突的 HAL interface 版本（如 telephony/相机/指纹/AON）。",
			match: func(lowTag, lowMsg string) bool {
				return strings.Contains(lowMsg, "vintf") && (strings.Contains(lowMsg, "incompatible") || strings.Contains(lowMsg, "not found") || strings.Contains(lowMsg, "failed")) ||
					(strings.Contains(lowTag, "hwservicemanager") && strings.Contains(lowMsg, "gettransport"))
			},
		},
		{
			id:         "audio_policy_conflict",
			severity:   "warn",
			title:      "音频路由 / audio_policy_configuration 冲突",
			suggestion: "GSI 或跨品牌外放无声常见原因：检查 vendor 与 system 两侧 audio_policy_configuration.xml 是否冲突，可尝试移除 system 侧重复配置或对齐 vendor 侧 output 路由（MTK 另查 audio_device.xml）。",
			match: func(lowTag, lowMsg string) bool {
				return strings.Contains(lowMsg, "audio_policy_configuration") ||
					(strings.Contains(lowTag, "audioserver") && (strings.Contains(lowMsg, "error") || strings.Contains(lowMsg, "failed")))
			},
		},
		{
			id:         "bpf_kernel_mismatch",
			severity:   "warn",
			title:      "BPF_CGROUP / BPF_PROG 或 memevent 内核特性不兼容",
			suggestion: "跨版本移植新系统到旧内核底包时常见：需保留目标机原版内核/boot 或更换支持对应 BPF 版本的底包内核。",
			match: func(_, lowMsg string) bool {
				return strings.Contains(lowMsg, "bpf_cgroup") || strings.Contains(lowMsg, "bpf_prog") || strings.Contains(lowMsg, "memevent")
			},
		},
		{
			id:         "appzygote_crash",
			severity:   "warn",
			title:      "AppZygote 框架异常（常见致应用多开/WebView 闪退）",
			suggestion: "同品牌/跨版本移植中若出现应用多开闪退，请核查框架层 AppZygote（com.android.internal.os.AppZygote）与目标内核/SELinux 策略兼容性。",
			match: func(_, lowMsg string) bool {
				return strings.Contains(lowMsg, "appzygote")
			},
		},
		{
			id:         "avb_size_or_verity",
			severity:   "error",
			title:      "AVB 校验 / dm-verity 失败",
			suggestion: "核对自定义签名镜像的 --partition_size 是否与原厂分区大小完全一致；已解锁机型可刷入 flags=3 的关闭校验 vbmeta.img。",
			match: func(lowTag, lowMsg string) bool {
				return strings.Contains(lowMsg, "avb_slot_verify") || strings.Contains(lowMsg, "dm-verity") || strings.Contains(lowMsg, "error_verification")
			},
		},
		{
			id:         "selinux_avc_denials",
			severity:   "warn",
			title:      "检测到 SELinux avc: denied 拦截",
			suggestion: "点击下方「提取 SELinux 策略 (.te)」即可自动合并去重并生成 allow 补丁规则，支持一键导出或发送到移植看板 SELinux 卡片。",
			match: func(_, lowMsg string) bool {
				return strings.Contains(lowMsg, "avc:") && strings.Contains(lowMsg, "denied")
			},
		},
	}

	filterKeywords := map[string]string{
		"fs_mgr_mount_shared_blocks": "fs_mgr",
		"servicemanager_odm_dep":     "ServiceManager",
		"vintf_hal_mismatch":         "vintf",
		"audio_policy_conflict":      "audio_policy",
		"bpf_kernel_mismatch":        "bpf_",
		"appzygote_crash":            "appzygote",
		"avb_size_or_verity":         "avb_slot_verify",
		"selinux_avc_denials":        "avc:",
	}

	hits := make(map[string]int)
	samples := make(map[string]string)
	sampleIDs := make(map[string]uint64)
	for i, l := range lines {
		lowTag := strings.ToLower(l.Tag)
		lowMsg := strings.ToLower(l.Message)
		for _, r := range rules {
			if r.match(lowTag, lowMsg) {
				hits[r.id]++
				if samples[r.id] == "" {
					samples[r.id] = l.Raw
					if l.ID > 0 {
						sampleIDs[r.id] = l.ID
					} else {
						sampleIDs[r.id] = uint64(i + 1)
					}
				}
			}
		}
	}

	var out []PortingDiagnosticHint
	for _, r := range rules {
		if hits[r.id] > 0 {
			out = append(out, PortingDiagnosticHint{
				ID:            r.id,
				Severity:      r.severity,
				Title:         r.title,
				Hits:          hits[r.id],
				SampleLineID:  sampleIDs[r.id],
				FilterKeyword: filterKeywords[r.id],
				SampleLine:    samples[r.id],
				Suggestion:    r.suggestion,
			})
		}
	}
	return out
}
