package porting

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PresetKind distinguishes executable/prefill/check/hint presets.
type PresetKind string

const (
	PresetKindExecute PresetKind = "execute"
	PresetKindPrefill PresetKind = "prefill"
	PresetKindCheck   PresetKind = "check"
	PresetKindHint    PresetKind = "hint"
)

// PortingPreset is a built-in (or user-defined) selectable preset that inserts
// pre-configured, fully editable cards/rules into a Porting Kanban board.
// Presets are opt-in (default unchecked), non-blocking, and never invent preflight gates.
type PortingPreset struct {
	ID                string     `json:"id" yaml:"id"`
	AliasIDs          []string   `json:"aliasIds,omitempty" yaml:"aliasIds,omitempty"`
	Category          string     `json:"category" yaml:"category"`
	CategoryLabel     string     `json:"categoryLabel" yaml:"categoryLabel"`
	Title             string     `json:"title" yaml:"title"`
	Kind              PresetKind `json:"kind" yaml:"kind"`
	Batch             int        `json:"batch" yaml:"batch"`
	Scenario          string     `json:"scenario" yaml:"scenario"`
	SourceNote        string     `json:"sourceNote" yaml:"sourceNote"`
	Caveat            string     `json:"caveat,omitempty" yaml:"caveat,omitempty"`
	VerifiedStatus    string     `json:"verifiedStatus" yaml:"verifiedStatus"` // "unverified_on_device" | "sample_verified"
	Available         bool       `json:"available" yaml:"available"`
	UnavailableReason string     `json:"unavailableReason,omitempty" yaml:"unavailableReason,omitempty"`
	Cards             []Card     `json:"cards" yaml:"cards"`
}

// PresetApplyResult summarizes inserting one or more presets into a Kanban board.
type PresetApplyResult struct {
	Board           Board    `json:"board"`
	AppliedIDs      []string `json:"appliedIds"`
	InsertedCardIDs []string `json:"insertedCardIds"`
	Warnings        []string `json:"warnings,omitempty"`
	Summary         string   `json:"summary"`
}

func cloneCardsWithFreshIDs(src []Card) []Card {
	out := make([]Card, 0, len(src))
	for _, c := range src {
		raw, err := json.Marshal(c)
		if err != nil {
			continue
		}
		var dup Card
		if json.Unmarshal(raw, &dup) != nil {
			continue
		}
		dup.ID = NewID("card")
		if dup.Config == nil {
			dup.Config = map[string]any{}
		}
		out = append(out, dup)
	}
	return out
}

func presetCard(cardType CardType, col ColumnID, title, subtitle, note string, enabled bool, cfg map[string]any) Card {
	c := NewCard(cardType, col)
	if title != "" {
		c.Title = title
	}
	c.Subtitle = subtitle
	c.Note = note
	c.Enabled = enabled
	if !enabled {
		c.Status = StatusSkipped
	} else {
		c.Status = StatusConfigured
	}
	if cfg != nil {
		c.Config = cfg
	}
	return c
}

// BuiltinPortingPresets returns all 41 independent presets (42 entries counting B3 as alias of F1)
// derived verbatim from the collected porting notes, keeping unavailable items explicitly gated
// until their required engine capabilities are ready.
func BuiltinPortingPresets() []PortingPreset {
	return []PortingPreset{
		// ==================== A. 跨品牌官改通用修复 ====================
		{
			ID:             "A1",
			Category:       "A",
			CategoryLabel:  "A. 跨品牌官改通用修复",
			Title:          "5G 开关丢失修复：ro.product.mod_device 改回本机型号",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "移植 MIUI/HyperOS 后 5G 开关消失；ro.product.mod_device 被改成底包机型导致与 product 对不上时，改回本机型号并同步修改所有 build.prop 中的同名定义。",
			SourceNote:     "来源：Ropes 移植经验帖（第七章 prop 同键多处定义覆盖规律）；未真机验证。",
			Caveat:         "预设不预填具体型号，插入后请填写本机型号；留空执行会报错，不会写入空值。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionProps, ColDecision, "Prop 规则：5G 开关修复 (ro.product.mod_device)",
					"需填写本机型号（将同步修改所有 build.prop 中的同名键）",
					"预设 A1：将 ro.product.mod_device 改回本机型号，解决移植后 5G 开关丢失。留空执行将报错，不写空值。", true,
					map[string]any{
						"presetRules": []map[string]any{
							{
								"key":           "ro.product.mod_device",
								"choice":        "custom",
								"customValue":   "",
								"requireValue":  true,
								"applyAllFiles": true,
								"hint":          "填写目标本机型号（如 venus / mondrian），所有 build.prop 中同名定义将一并修改",
							},
						},
					}),
			},
		},
		{
			ID:             "A2",
			Category:       "A",
			CategoryLabel:  "A. 跨品牌官改通用修复",
			Title:          "DC 调光/自适应刷新亮度跳动修复：删 displayconfig 与 disp_param",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "移植后自适应刷新率亮度跳动、光感不准，删除 product/vendor 侧 4 处 displayconfig 与 disp_param 目录。",
			SourceNote:     "来源：Ropes 移植经验帖；原作者提醒亮度跳动不一定是此原因，仅作排查项之一；未真机验证。",
			Caveat:         "将删除 4 处目录（如部分目录不存在，会在结果摘要中逐条明说未命中，其余照常处理），支持快照回滚。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：删除 displayconfig 与 disp_param（4 处目录）",
					"删除 product/vendor 侧 4 处 DC 调光配置目录",
					"预设 A2：原作者提醒自适应刷新亮度跳动不一定是此原因；不存在的目录会明确提示未命中。", true,
					map[string]any{
						"rules": []map[string]any{
							{"op": "delete_dir", "targetRel": "product/etc/displayconfig"},
							{"op": "delete_dir", "targetRel": "product/etc/disp_param"},
							{"op": "delete_dir", "targetRel": "vendor/etc/displayconfig"},
							{"op": "delete_dir", "targetRel": "vendor/etc/disp_param"},
						},
					}),
			},
		},
		{
			ID:             "A3",
			Category:       "A",
			CategoryLabel:  "A. 跨品牌官改通用修复",
			Title:          "焕新存储 FBO 服务迁 product（需手选路径）",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "移植 MIUI 后焕新存储 FBO 无法触发：FBO 服务原在 system，合并后无权限读写 /data，需把 FBO 服务迁到 product。",
			SourceNote:     "来源：Ropes 移植经验帖（资料未写清 FBO 服务的具体文件名/路径，不预填猜测路径）；未真机验证。",
			Caveat:         "触发条件：UFS、充电中、电量>75%、电池<35°C、熄屏、凌晨 0–5 点，连电脑 ADB 会阻止触发（普通充电器可）；无焕新存储开关的机型不支持 FBO 不用管。插入后请手工填写源/目标路径，未填写直接运行会报错。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：FBO 服务跨分区迁移（system → product）",
					"资料未写清具体文件名，请手动填写源/目标路径后再执行",
					"预设 A3：把用户选定的 FBO 服务从 system 移动到 product 对应位置。触发条件：UFS、充电中、电量>75%、电池<35°C、熄屏、凌晨0-5点、不可连电脑ADB。", true,
					map[string]any{
						"rules": []map[string]any{
							{
								"op":         "move",
								"sourcePath": "",
								"targetRel":  "",
							},
						},
					}),
			},
		},
		{
			ID:             "A4",
			Category:       "A",
			CategoryLabel:  "A. 跨品牌官改通用修复",
			Title:          "跨品牌分区取舍预设（供体系统半 + 底包硬件半）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "跨品牌官改做包（如小米11←一加13 ColorOS17、ColorOS/OriginOS/Flyme 通刷）：取供体 system/system_ext/product/my_*，留底包 vendor/odm/vendor_dlkm 与 kernel 相关分区。",
			SourceNote:     "来源：跨品牌完整经验与通刷帖一致做法；未真机验证。",
			Caveat:         "boot/init_boot/vendor_boot/dtbo/recovery 始终保持目标机原版；super 空间超限时请删减 product 或精简预装；请同时核对底包 ro.product.model 对版（不自动改）。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionPartitions, ColDecision, "分区取舍：跨品牌（供体系统半 + 底包硬件半）",
					"供体取 system/system_ext/product/my_*；底包留 vendor/odm/vendor_dlkm/boot 等",
					"预设 A4：跨品牌分区取舍策略；请确认底包 ro.product.model 与本机对版（不自动改动）。", true,
					map[string]any{
						"presetStrategy": "cross_brand_half",
						"rows": []map[string]any{
							{"name": "system", "inSuper": true, "action": "donor"},
							{"name": "system_ext", "inSuper": true, "action": "donor"},
							{"name": "product", "inSuper": true, "action": "donor"},
							{"name": "my_bigball", "inSuper": true, "action": "donor"},
							{"name": "my_carrier", "inSuper": true, "action": "donor"},
							{"name": "my_company", "inSuper": true, "action": "donor"},
							{"name": "my_engineering", "inSuper": true, "action": "donor"},
							{"name": "my_heytap", "inSuper": true, "action": "donor"},
							{"name": "my_manifest", "inSuper": true, "action": "donor"},
							{"name": "my_preload", "inSuper": true, "action": "donor"},
							{"name": "my_product", "inSuper": true, "action": "donor"},
							{"name": "my_region", "inSuper": true, "action": "donor"},
							{"name": "my_stock", "inSuper": true, "action": "donor"},
							{"name": "vendor", "inSuper": true, "action": "base"},
							{"name": "odm", "inSuper": true, "action": "base"},
							{"name": "vendor_dlkm", "inSuper": true, "action": "base"},
							{"name": "boot", "inSuper": false, "action": "base"},
							{"name": "init_boot", "inSuper": false, "action": "base"},
							{"name": "vendor_boot", "inSuper": false, "action": "base"},
							{"name": "dtbo", "inSuper": false, "action": "base"},
							{"name": "recovery", "inSuper": false, "action": "base"},
						},
					}),
			},
		},
		{
			ID:             "A5",
			Category:       "A",
			CategoryLabel:  "A. 跨品牌官改通用修复",
			Title:          "通刷包导出预设（只刷 super + vbmeta_system + fastboot -w）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "ColorOS 17 等通刷式发布：保留各机型原底包，仅刷 super.img 与 vbmeta_system.img，并执行 fastboot -w 清数据后重启。",
			SourceNote:     "来源：ColorOS 17 通刷帖与教程第四章命令形态；未真机验证。",
			Caveat:         "导出目录只包含 super 与 vbmeta_system 两个镜像及刷机脚本（含 fastboot -w）；若缺少任一镜像会明确报错不静默输出残缺包。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputExportFastboot, ColOutput, "导出线刷包：通刷组合（super + vbmeta_system）",
					"仅导出 super.img + vbmeta_system.img，脚本含 fastboot -w",
					"预设 A5：通刷包导出组合（fastboot flash super / vbmeta_system + fastboot -w + fastboot reboot）。", true,
					map[string]any{
						"onlyPartitions": []string{"super", "vbmeta_system"},
						"wipeData":       true,
					}),
			},
		},

		// ==================== B. GSI 修复 ====================
		{
			ID:             "B1",
			Category:       "B",
			CategoryLabel:  "B. GSI 修复",
			Title:          "GSI 外放无声修复（删 system 侧 audio_policy_configuration.xml）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "GSI 刷入后外放无声：vendor 与 system 两侧 audio_policy_configuration.xml 冲突，删除 system 侧同名文件。",
			SourceNote:     "来源：GSI 修复经验帖（MTK 机型另查 audio_device.xml，资料未写清具体改法仅提示不自动改）；未真机验证。",
			Caveat:         "请先在卡片内点击「在工作树搜索同名文件」确认实际相对路径（不同 GSI 位于 system/etc 或 etc 下）；刷机后重启 audioserver 属于设备侧动作，不在改包阶段执行。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：GSI 删除 system 侧 audio_policy_configuration.xml",
					"请先搜索工作树确认实际路径；MTK 机型另查 audio_device.xml（仅提示）",
					"预设 B1：① 删除 system 工作树中的 audio_policy_configuration.xml（请先搜索确认实际相对路径，目标不存在会明说未命中）；② MTK 机型请手工检查 audio_device.xml（资料未写清具体改法，不自动修改）；③ 刷机后请在设备侧重启 audioserver。", true,
					map[string]any{
						"searchHintFile": "audio_policy_configuration.xml",
						"mtkHintFile":    "audio_device.xml",
						"rules": []map[string]any{
							{"op": "delete_file", "targetRel": "etc/audio_policy_configuration.xml"},
						},
					}),
			},
		},
		{
			ID:             "B2",
			Category:       "B",
			CategoryLabel:  "B. GSI 修复",
			Title:          "GSI 兼容 prop 对齐（ro.build.version.sdk）",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "华为智选等机型开 GSI 兼容修复之一：调整 ro.build.version.sdk 对齐兼容。",
			SourceNote:     "来源：华为智选开 GSI 经验帖（资料未给具体数值，不预填）；未真机验证。",
			Caveat:         "插入后请手动填写目标 SDK 数值（如 33 / 34）；留空执行将报错，不会写入空值。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionProps, ColDecision, "Prop 规则：GSI 对齐 ro.build.version.sdk",
					"需填写目标 SDK 数值（留空执行会报错）",
					"预设 B2：将 ro.build.version.sdk 设为目标值（同步修改所有 build.prop 中的同名键）。", true,
					map[string]any{
						"presetRules": []map[string]any{
							{
								"key":           "ro.build.version.sdk",
								"choice":        "custom",
								"customValue":   "",
								"requireValue":  true,
								"applyAllFiles": true,
								"hint":          "填写目标 ro.build.version.sdk 数值（资料未指定固定值）",
							},
						},
					}),
			},
		},
		// Note: B3 is an alias of F1 (declared via F1.AliasIDs=["B3"]) so it is not duplicated.
		{
			ID:             "B4",
			Category:       "B",
			CategoryLabel:  "B. GSI 修复",
			Title:          "GSI 空间腾位（分区取舍标记删除 product）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "GSI 或跨品牌移植 super 空间不足时，在分区取舍中将 product 标为不取/删除以腾出空间。",
			SourceNote:     "来源：资料第二、六章 super 腾位常规做法；未真机验证。",
			Caveat:         "仅调整分区取舍决策并更新空间条估算，不直接删除工作树文件。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionPartitions, ColDecision, "分区取舍：GSI 腾位（移除 product）",
					"将 product 标为 drop（不取），释放 super 空间",
					"预设 B4：在分区取舍中把 product 标为 drop，仅影响取舍决策与空间估算。", true,
					map[string]any{
						"presetStrategy": "gsi_drop_product",
						"rows": []map[string]any{
							{"name": "system", "inSuper": true, "action": "donor"},
							{"name": "product", "inSuper": true, "action": "drop"},
							{"name": "vendor", "inSuper": true, "action": "base"},
							{"name": "odm", "inSuper": true, "action": "base"},
						},
					}),
			},
		},
		{
			ID:             "B5",
			Category:       "B",
			CategoryLabel:  "B. GSI 修复",
			Title:          "GSI 无触摸恢复脚本（写触摸/震动节点）【提示型】",
			Kind:           PresetKindHint,
			Batch:          1,
			Scenario:       "动画结束后向触摸/震动节点写值触发恢复；GSI 不写 bootprof 时用脚本定时写。",
			SourceNote:     "来源：资料第十章；节点路径/值资料未写清，不自行编造，仅作模板占位。",
			Caveat:         "模板默认禁用、命令留空，插入后不会自动执行任何命令；请在确认本机真实节点路径与写入值后再自行填写并启用。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyScript, ColModify, "自定义脚本模板：GSI 触摸/震动节点恢复（节点路径/值资料未写清）",
					"【提示型占位】默认禁用，命令留空，不自动执行",
					"预设 B5（提示型）：资料第十章提及动画结束后向触摸/震动节点写值触发恢复，但节点路径/值资料未写清，不自行编造。请确认目标机真实节点后再填写。", false,
					map[string]any{
						"command": "",
					}),
			},
		},
		{
			ID:             "B6",
			Category:       "B",
			CategoryLabel:  "B. GSI 修复",
			Title:          "Treble 设置关强制加密 / disable-verity",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "华为/智选刷 GSI 流程中移除 fstab 强制加密标志，并在发布说明记录刷机阶段格式化 data 与 disable-verity 步骤。",
			SourceNote:     "来源：华为/智选 GSI 经验帖；未真机验证。",
			Caveat:         "改包阶段仅按 fstab 卡片既有逻辑修补加密标志；disable-verity 与格式化 data 属于刷机阶段动作，写入发布说明而非在改包阶段假装执行。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFstab, ColModify, "fstab 对齐：关闭强制加密（Treble/GSI）",
					"移除 fileencryption / forceencrypt 等强制加密标志",
					"预设 B6：仅修改 fstab 强制加密标志；disable-verity 属于刷机阶段动作。", true,
					map[string]any{
						"disableAvb": false,
						"disableEnc": true,
						"convertFs":  "none",
					}),
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明补充：GSI 格式化 data 与 disable-verity",
					"记录刷机阶段的格式化 data 与 disable-verity 提醒",
					"预设 B6：刷机阶段动作说明。", true,
					map[string]any{
						"flashSteps": "1. 刷入 GSI system.img 及关校验 vbmeta\n2. 刷机阶段格式化 data（fastboot -w 或 Recovery Format Data）\n3. 如机型需要，在刷机阶段刷入 disable-verity",
					}),
			},
		},

		// ==================== C. prop / VINTF ====================
		{
			ID:             "C1",
			Category:       "C",
			CategoryLabel:  "C. prop / VINTF",
			Title:          "Prop 合并默认规则预设（机型标识取目标、版本取供体）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "同品牌/跨品牌移植通用：机型标识类（ro.product.*、fingerprint）默认建议取目标底包，系统版本类建议取供体，冲突键逐个确认不一键全取一边。",
			SourceNote:     "来源：资料第四、七章；复用已有 DefaultPropChoice 启发式规则，未真机验证。",
			Caveat:         "所有建议值仅作初始推荐，插入后可逐项修改；未点击执行前不会改动任何工作树文件。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionProps, ColDecision, "Prop 合并：默认规则（机型取目标 · 版本取供体）",
					"扫描后按默认建议分类，每项可手动调整",
					"预设 C1：机型标识类（ro.product.*、fingerprint）建议取底包，系统版本类建议取供体；不自动应用，请扫描后逐项确认。", true,
					map[string]any{
						"defaultRuleMode": "device_base_version_donor",
					}),
			},
		},
		{
			ID:             "C2",
			Category:       "C",
			CategoryLabel:  "C. prop / VINTF",
			Title:          "单功能移植 prop 对齐（ro.build.version.incremental）",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "AON 等单功能移植时，将 ro.build.version.incremental 对齐为供体版本值。",
			SourceNote:     "来源：AON 单功能移植经验帖；未真机验证。",
			Caveat:         "插入后请填写供体版本值；留空执行会报错，不会写入空值。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionProps, ColDecision, "Prop 规则：对齐 ro.build.version.incremental",
					"需填写供体 ro.build.version.incremental 值（留空报错）",
					"预设 C2：单功能移植版本对齐，支持单独勾选或配合 G1 使用。", true,
					map[string]any{
						"presetRules": []map[string]any{
							{
								"key":           "ro.build.version.incremental",
								"choice":        "custom",
								"customValue":   "",
								"requireValue":  true,
								"applyAllFiles": true,
								"hint":          "填写供体固件的 ro.build.version.incremental 版本号",
							},
						},
					}),
			},
		},
		{
			ID:             "C3",
			Category:       "C",
			CategoryLabel:  "C. prop / VINTF",
			Title:          "VINTF interface 改供体（单功能移植）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "AON 等单功能移植需把 odm/etc/vintf/manifest_oplus_aon.xml 的 interface 对齐为供体版本（其他功能可修改目标路径）。",
			SourceNote:     "来源：AON 移植经验帖（路径逐字来自资料）；未真机验证。",
			Caveat:         "默认走 copy_from_donor 从供体复制对应 manifest；如需只替换 XML 内 interface 片段，可把第一条改为 text_replace 并填写查找文本。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：VINTF manifest 改供体（默认复制）",
					"默认 copy_from_donor 复制 odm/etc/vintf/manifest_oplus_aon.xml，可改路径或切文本替换",
					"预设 C3：优先从供体复制对应 VINTF manifest 到目标同路径；其他功能可修改 targetRel/sourcePath，或改为 text_replace 替换 interface 段。", true,
					map[string]any{
						"rules": []map[string]any{
							{
								"op":         "copy_from_donor",
								"sourcePath": "odm/etc/vintf/manifest_oplus_aon.xml",
								"targetRel":  "odm/etc/vintf/manifest_oplus_aon.xml",
							},
						},
					}),
			},
		},
		{
			ID:             "C4",
			Category:       "C",
			CategoryLabel:  "C. prop / VINTF",
			Title:          "VINTF HAL 版本核对提示（telephony 等，只检查不改文件）",
			Kind:           PresetKindCheck,
			Batch:          1,
			Scenario:       "5G-A 不显示排查：先查底包 modem/基带，再核对 vendor/etc/vintf/manifest 中 telephony HAL 与 framework 版本是否匹配。",
			SourceNote:     "来源：5G-A 排查经验帖（资料未给「改成多少」的通用规则，只报告不自动改）；未真机验证。",
			Caveat:         "此卡片设为 inspectOnly=true，仅扫描并并排报告供体与底包 telephony 等 HAL 版本及缺失侧，绝不修改任何 XML 文件。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyVintf, ColModify, "VINTF 只读核对：telephony 等 HAL 版本对照",
					"只扫描报告供体 vs 底包版本与缺失侧，不自动修改文件",
					"预设 C4（检查型）：核对 telephony 等 HAL 在供体与底包 VINTF 中的版本差异，仅输出报告不改动文件。", true,
					map[string]any{
						"inspectOnly":      true,
						"filterHals":       []string{"telephony"},
						"mergeMissingHals": false,
						"relaxMatrix":      false,
					}),
			},
		},
		{
			ID:             "C5",
			Category:       "C",
			CategoryLabel:  "C. prop / VINTF",
			Title:          "VINTF 合并缺失 HAL / 放宽 matrix 预设",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "跨品牌移植 VINTF 对齐：默认仅合并供体缺失 HAL 到目标 manifest，放宽 compatibility matrix 默认关闭。",
			SourceNote:     "来源：资料第五章跨品牌 VINTF 对齐做法；未真机验证。",
			Caveat:         "放宽 matrix（标记 optional=\"true\"）属于放宽兼容检查，默认关闭，需要时请手动勾选。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyVintf, ColModify, "VINTF 处理：合并缺失 HAL（matrix 放宽默认关闭）",
					"默认 mergeMissingHals=true，relaxMatrix=false（放宽兼容检查需手开）",
					"预设 C5：默认只合并供体缺失 HAL；放宽 compatibility matrix 会放宽兼容检查，请按需手动开启。", true,
					map[string]any{
						"mergeMissingHals": true,
						"relaxMatrix":      false,
					}),
			},
		},

		// ==================== D. SELinux ====================
		{
			ID:             "D1",
			Category:       "D",
			CategoryLabel:  "D. SELinux",
			Title:          "Permissive 发布标注预设",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "OriginOS/Flyme 等移植包以 Permissive 模式发布时，如实标注 SELinux 状态。",
			SourceNote:     "来源：资料第五章发布纪律；未真机验证。",
			Caveat:         "同时预填 SELinux 卡 permissive 开关与发布说明卡的「SELinux：Permissive」字段；关闭或删除预设后不再出现。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifySELinux, ColModify, "SELinux 配置：Permissive 开关",
					"开启 permissive 标记（发布说明同步注明）",
					"预设 D1：开启 SELinux Permissive 开关并在发布说明中明示。", true,
					map[string]any{
						"permissive": true,
					}),
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明：标注 SELinux Permissive",
					"发布文本明确包含「SELinux：Permissive」",
					"预设 D1：如实标注 SELinux 状态为 Permissive。", true,
					map[string]any{
						"selinuxMode": "Permissive",
					}),
			},
		},
		{
			ID:             "D2",
			Category:       "D",
			CategoryLabel:  "D. SELinux",
			Title:          "denied 日志补规则预设（勾选式写入 plat_sepolicy.cil）",
			Kind:           PresetKindPrefill,
			Batch:          2,
			Scenario:       "移植初期收集 avc: denied 日志，去重聚合后逐条勾选写入 plat_sepolicy.cil，逐步向 Enforcing 推进。",
			SourceNote:     "来源：资料第五章 K70 Pro 严格模式经验；相机/性能/常规分组为工具辅助分类（非资料结论）；未真机验证。",
			Caveat:         "所有解析出的候选规则默认全不勾选；写入走快照并支持失败自动回滚（已修复 N3 回滚路径约束）。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifySELinux, ColModify, "SELinux 策略修补：avc denied 勾选式补规则",
					"导入/粘贴 denied 日志 → 逐条勾选 → 写 plat_sepolicy.cil（默认全不勾）",
					"预设 D2：复用 denied 日志解析与 diff 预览；写入失败时自动回滚，原 cil 文件完好。", true,
					map[string]any{
						"permissive":          false,
						"targetPolicyRelPath": "etc/selinux/plat_sepolicy.cil",
						"targetPolicyFormat":  "cil",
						"avcSelectedIds":      []string{},
					}),
			},
		},
		{
			ID:             "D3",
			Category:       "D",
			CategoryLabel:  "D. SELinux",
			Title:          "Enforcing 目标检查（secilc 编译验证）",
			Kind:           PresetKindCheck,
			Batch:          2,
			Scenario:       "补完 plat_sepolicy.cil 规则后，调用外部 secilc 编译验证策略语法是否通过。",
			SourceNote:     "来源：资料第五章严格模式闭环；未真机验证。",
			Caveat:         "依赖外部 secilc 可执行文件（可在「设置 → 工具链」配置）；缺少 secilc 时明确提示缺工具并标注「未验证」，绝不假报通过。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifySELinux, ColModify, "SELinux 检查：secilc 编译验证（Enforcing 闭环）",
					"调用外部 secilc 验证 plat_sepolicy.cil；缺工具时明说未验证",
					"预设 D3：写入后或单独触发 secilc 编译检查，编译失败指出报错行；工具缺失时明说未验证。", true,
					map[string]any{
						"permissive":          false,
						"targetPolicyRelPath": "etc/selinux/plat_sepolicy.cil",
						"verifySecilc":        true,
					}),
			},
		},

		// ==================== E. super / 分区 / 文件系统 ====================
		{
			ID:             "E-预1",
			Category:       "E",
			CategoryLabel:  "E. super / 分区 / 文件系统",
			Title:          "同品牌跨机型分区取舍预设（super + vbmeta_system + vbmeta）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "努比亚领先版→标准版等同品牌跨机型移植：只刷 super.img、vbmeta_system.img、vbmeta.img 并清数据，boot/init_boot/vendor_boot/recovery 用目标机原版。",
			SourceNote:     "来源：同品牌跨机型经验帖与华为平板变体分支；未真机验证。",
			Caveat:         "华为平板变体分支：可先删 system/vendor/product/odm/odm_dlkm/vbmeta_system/vbmeta_vendor 并清 userdata/cache 后刷移植 super，或先刷原厂大版本只刷 super、保留原厂 kernel/vendor_boot。回退请刷回原版三镜像并清数据。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardDecisionPartitions, ColDecision, "分区取舍：同品牌跨机型（三镜像刷法）",
					"保留目标机 boot/init_boot/vendor_boot/recovery",
					"预设 E-预1：同品牌跨机型分区取舍；华为平板变体分支见预设说明。", true,
					map[string]any{
						"presetStrategy": "same_brand_super_vbmeta",
						"rows": []map[string]any{
							{"name": "system", "inSuper": true, "action": "donor"},
							{"name": "system_ext", "inSuper": true, "action": "donor"},
							{"name": "product", "inSuper": true, "action": "donor"},
							{"name": "vendor", "inSuper": true, "action": "base"},
							{"name": "odm", "inSuper": true, "action": "base"},
							{"name": "vbmeta", "inSuper": false, "action": "base"},
							{"name": "vbmeta_system", "inSuper": false, "action": "base"},
							{"name": "boot", "inSuper": false, "action": "drop"},
							{"name": "init_boot", "inSuper": false, "action": "drop"},
							{"name": "vendor_boot", "inSuper": false, "action": "drop"},
							{"name": "recovery", "inSuper": false, "action": "drop"},
						},
					}),
				presetCard(CardOutputExportFastboot, ColOutput, "导出线刷包：三镜像（super + vbmeta_system + vbmeta）",
					"仅导出 super/vbmeta_system/vbmeta，脚本含 fastboot -w",
					"预设 E-预1：fastboot flash super / vbmeta_system / vbmeta + fastboot -w + fastboot reboot。", true,
					map[string]any{
						"onlyPartitions": []string{"super", "vbmeta_system", "vbmeta"},
						"wipeData":       true,
					}),
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明：同品牌三镜像刷法与回退说明",
					"附带原版三镜像回退指引与华为平板变体说明",
					"预设 E-预1：发布与回退说明。", true,
					map[string]any{
						"flashSteps":   "fastboot flash super images/super.img\nfastboot flash vbmeta_system images/vbmeta_system.img\nfastboot flash vbmeta images/vbmeta.img\nfastboot -w\nfastboot reboot",
						"rollbackNote": "回退方法：刷回目标机原厂 super.img、vbmeta_system.img、vbmeta.img 后执行 fastboot -w 清数据重启。",
						"extraNotes":   "华为平板变体参考：删 system/vendor/product/odm/odm_dlkm/vbmeta_system/vbmeta_vendor 并清 userdata/cache 后刷移植 super，或先刷原厂大版本只刷 super、保留原厂 kernel/vendor_boot。",
					}),
			},
		},
		{
			ID:             "E-预2",
			Category:       "E",
			CategoryLabel:  "E. super / 分区 / 文件系统",
			Title:          "EROFS 保留 + lz4hc 打包预设",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "保留 EROFS 不转 ext4，回打包时显式指定 lz4hc 压缩算法（未指定或无压缩在部分机型会卡 logo）。",
			SourceNote:     "来源：EROFS 移植经验帖；源码复核：erofslab 默认沿用原镜像压缩参数而非强制 lz4hc，本预设显式锁定 lz4hc,9 并在结果摘要写明算法；未真机验证。",
			Caveat:         "在 Super 重组自动回打包 EROFS 工作树时强制使用 lz4hc,9 压缩算法。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputSuper, ColOutput, "Super 重组：EROFS 保留 + lz4hc 压缩",
					"自动回打包 EROFS 分区时显式指定 lz4hc,9 压缩算法",
					"预设 E-预2：保留 EROFS 并强制使用 lz4hc,9 压缩，结果摘要写明实际算法。", true,
					map[string]any{
						"erofsCompressor": "lz4hc,9",
						"sparseMode":      "keep",
						"allowResize":     true,
					}),
			},
		},
		{
			ID:             "E-预3",
			Category:       "E",
			CategoryLabel:  "E. super / 分区 / 文件系统",
			Title:          "lpmake super 打包参数预设",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "super 重组参数预填：--metadata-size 65536、--super-name super、--device super:<底包实际物理大小>、--virtual-ab --sparse --alignment=1048576。",
			SourceNote:     "来源：super 重组资料逐字参数；物理大小从目标底包 super.img 实际读取，不预填猜测数字；未真机验证。",
			Caveat:         "动态分区总大小超过底包 super 物理容量时，重组前即明说具体超出字节数；报 metadata too small 时需加大 metadata 或删减分区。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputSuper, ColOutput, "Super 重组：lpmake 标准参数（Sparse + 1MiB 对齐）",
					"--metadata-size 65536 / --alignment=1048576 / --sparse（容量取底包实际值）",
					"预设 E-预3：物理大小从底包 super.img 读取；超限时明确报告超出字节数。", true,
					map[string]any{
						"sparseMode":    "sparse",
						"allowResize":   true,
						"metadataSize":  65536,
						"superName":     "super",
						"alignment":     1048576,
						"virtualABNote": true,
					}),
			},
		},
		{
			ID:             "E-预4",
			Category:       "E",
			CategoryLabel:  "E. super / 分区 / 文件系统",
			Title:          "ext4 shared_blocks 展开检测与重打预设",
			Kind:           PresetKindCheck,
			Batch:          1,
			Scenario:       "原厂 ext4 分区开启 shared_blocks（EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS=0x4000）时 fs_mgr 拒绝挂载会卡 logo。",
			SourceNote:     "来源：ext4 shared_blocks 排查资料；源码复核：imgengine.InspectImage 已检测 0x4000 标志，RepackExt4 用 mke2fs 重建新镜像时自动消除 shared_blocks；未真机验证。",
			Caveat:         "本预设在 Super 重组/检视时检测源 ext4 镜像是否带 shared_blocks 并在摘要报告检测及重打消除状态；不静默跳过。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputSuper, ColOutput, "Super 重组：ext4 shared_blocks 检测与重打核验",
					"检测 EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS 并在摘要报告消除状态",
					"预设 E-预4：核验输入/回打包 ext4 镜像是否存在 shared_blocks（OmniForge RepackExt4 通过 mke2fs 重建自动消除）。", true,
					map[string]any{
						"checkExt4SharedBlocks": true,
						"sparseMode":            "keep",
						"allowResize":           true,
					}),
			},
		},
		{
			ID:             "E-预5",
			Category:       "E",
			CategoryLabel:  "E. super / 分区 / 文件系统",
			Title:          "只换 vendor_boot 导出 + ramdisk 体积上限提示",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "Recovery 深度移植等场景：仅替换并导出 vendor_boot.img（不动 system/super/vbmeta），回打包时对比 vendor_ramdisk 体积与原分区上限。",
			SourceNote:     "来源：Recovery 深度移植经验帖（原帖 56.62 MiB / 64 MiB 为该机型个案，不作通用上限）；未真机验证。",
			Caveat:         "导出组合仅含 vendor_boot.img；在 Boot/Vendor_Boot 工作室回打包时会自动对比原分区容量并在超限时明说超出字节数（N6）。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputExportFastboot, ColOutput, "导出线刷包：仅 vendor_boot（不动 system/super/vbmeta）",
					"仅导出 vendor_boot.img；回打包时校验 ramdisk 体积上限",
					"预设 E-预5：只换 vendor_boot 导出组合；回打包请核对 vendor_boot 体积对比结果。", true,
					map[string]any{
						"onlyPartitions": []string{"vendor_boot"},
						"wipeData":       false,
					}),
			},
		},

		// ==================== F. AVB ====================
		{
			ID:             "F1",
			AliasIDs:       []string{"B3"},
			Category:       "F",
			CategoryLabel:  "F. AVB",
			Title:          "vbmeta 关校验预设（flags=3，兼 GSI 入口 B3）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "官改/GSI 普遍做法：重签 vbmeta 设置 flags=3（关闭 dm-verity 与 verification）；跨品牌常见三件套组合为 vbmeta + vbmeta_system + vbmeta_vendor。",
			SourceNote:     "来源：官改/GSI 资料（avbtool make_vbmeta_image --flags 3 --algorithm SHA256_RSA2048）；B3 与本条同一实现；未真机验证。",
			Caveat:         "签名密钥须由用户自备（不内置、不冒充原厂签名）；关校验属于安全降级，锁 BL 机型要求更严格。开启 flags=3 时跳过哈希同步并在摘要明说。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputAVB, ColOutput, "AVB 重签：关闭校验（flags=3 / B3 同款）",
					"设置 vbmeta flags=3（需用户自备私钥；支持三件套组合）",
					"预设 F1 / B3：关闭 AVB verity & verification（flags=3）。安全降级提示：仅限已解锁 BL 测试使用，密钥需自备。", true,
					map[string]any{
						"mode":                  "vbmeta",
						"flags":                 "3",
						"updatePartitionHashes": false,
						"vbmetaTripleSet":       true,
					}),
			},
		},
		{
			ID:             "F2",
			Category:       "F",
			CategoryLabel:  "F. AVB",
			Title:          "boot AVB hash footer 签名预设（MTK 自定义 Boot）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "MTK 自定义 Boot 签名（avbtool add_hash_footer）：指定目标机原厂 boot 分区精确大小并可选保留 com.android.build.boot.* 三个 prop。",
			SourceNote:     "来源：MTK 自定义 Boot 签名资料（原帖 67108864 为个案，不作通用值，必须填入本机实际分区大小）；未真机验证。",
			Caveat:         "partitionSize 留空由用户填写或从原厂 boot 读取确认，留空执行直接报错；可选保留 com.android.build.boot.{os_version,security_patch,fingerprint} 并在结果明示。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputAVB, ColOutput, "AVB 重签：boot hash footer 签名（需填原厂分区大小）",
					"add_hash_footer 模式：必须填写目标机 boot 分区精确字节数",
					"预设 F2：为 boot.img 添加 AVB2 hash footer 并使用用户自备密钥签名；不预填 67108864 作为通用大小。", true,
					map[string]any{
						"mode":                 "boot_hash_footer",
						"partitionName":        "boot",
						"partitionSize":        0,
						"preserveBootProps":    true,
						"bootOsVersion":        "",
						"bootSecurityPatch":    "",
						"bootBuildFingerprint": "",
					}),
			},
		},
		{
			ID:             "F3",
			Category:       "F",
			CategoryLabel:  "F. AVB",
			Title:          "AVB 重签同步哈希预设（不静默跳过 hashtree/链式描述符）",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "修改分区后保留校验并重签 vbmeta 同步哈希（与 F1 关校验二选一）。",
			SourceNote:     "来源：AVB 签名链与 v2.0.19 审计第 4 项修复要求；未真机验证。",
			Caveat:         "会自动同步匹配的 HashDescriptor；对于未同步的 hashtree 或链式描述符（vbmeta_system/vbmeta_vendor），会在结果摘要逐条明列，绝不静默跳过。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputAVB, ColOutput, "AVB 重签：保留 flags 并同步分区哈希",
					"同步匹配的 hash 描述符，明列所有未同步的 hashtree/chain 分区",
					"预设 F3：保持 flags 并同步分区哈希，所有未同步分区都会在摘要明确列出。", true,
					map[string]any{
						"mode":                  "vbmeta",
						"flags":                 "keep",
						"updatePartitionHashes": true,
					}),
			},
		},

		// ==================== G. 单功能移植依赖补齐 ====================
		{
			ID:             "G1",
			Category:       "G",
			CategoryLabel:  "G. 单功能移植依赖补齐",
			Title:          "单功能移植整套模板（以 AON 为例，可改名适配其他功能）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "把单个系统功能整套从供体搬到目标：VINTF manifest + vendor/system 侧 so 库 + priv-app 服务与权限 xml + 配置文件/目录 + ro.build.version.incremental 对齐。",
			SourceNote:     "来源：AON 单功能移植经验帖（评论区补充：内核模块 .ko 在 odm_dlkm 里查找）；未真机验证。",
			Caveat:         "每条规则可单独修改路径或删减；缺任一供体源文件时摘要逐条明说未命中；ELF 缺失 .so 依赖可用卡片内「一键补齐供体缺失依赖」（N7）进一步补齐。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：单功能移植清单（AON 模板，可改名）",
					"manifest + vendor/system so + priv-app + 权限/配置目录（缺源逐条明说）",
					"预设 G1：① 处理 init 专属服务/驱动；② vendor→odm；③ odm/etc/vintf/manifest_oplus_aon.xml；④ vendor/system 侧 libmi_aon*.so；⑤ priv-app/AONService 与权限 xml；⑥ fod.xml 与 fod 目录；⑦ 内核模块 .ko 在 odm_dlkm 中查找。", true,
					map[string]any{
						"rules": []map[string]any{
							{"op": "copy_from_donor", "sourcePath": "odm/etc/vintf/manifest_oplus_aon.xml", "targetRel": "odm/etc/vintf/manifest_oplus_aon.xml"},
							{"op": "copy_from_donor", "sourcePath": "vendor/lib64/libmi_aon_vendor.so", "targetRel": "odm/lib64/libmi_aon_vendor.so"},
							{"op": "copy_from_donor", "sourcePath": "system/lib64/libmi_aon.so", "targetRel": "system/lib64/libmi_aon.so"},
							{"op": "copy_dir", "sourcePath": "system/priv-app/AONService", "targetRel": "system/priv-app/AONService"},
							{"op": "copy_from_donor", "sourcePath": "system/etc/permissions/privapp-permissions-aon.xml", "targetRel": "system/etc/permissions/privapp-permissions-aon.xml"},
							{"op": "copy_from_donor", "sourcePath": "odm/etc/fod.xml", "targetRel": "odm/etc/fod.xml"},
							{"op": "copy_dir", "sourcePath": "odm/etc/fod", "targetRel": "odm/etc/fod"},
						},
					}),
				presetCard(CardDecisionProps, ColDecision, "Prop 规则：单功能版本对齐 (ro.build.version.incremental)",
					"需填写供体 ro.build.version.incremental 版本值（可禁用跳过）",
					"预设 G1 附带 C2 子项：如不需要改版本号可关闭此卡开关。", true,
					map[string]any{
						"presetRules": []map[string]any{
							{
								"key":           "ro.build.version.incremental",
								"choice":        "custom",
								"customValue":   "",
								"requireValue":  true,
								"applyAllFiles": true,
								"hint":          "填写供体 ro.build.version.incremental 值（不用可关闭此卡）",
							},
						},
					}),
			},
		},
		{
			ID:             "G2",
			Category:       "G",
			CategoryLabel:  "G. 单功能移植依赖补齐",
			Title:          "NFC/卡包借原厂提示预设【提示型】",
			Kind:           PresetKindHint,
			Batch:          1,
			Scenario:       "跨品牌移植时 NFC 建议保留目标原厂底包实现；车卡需先在原系统绑定再云端同步。",
			SourceNote:     "来源：红魔移植 HyperOS 经验帖（资料未写清具体文件清单，不自动搬文件）；未真机验证。",
			Caveat:         "纯提示型预设：仅在发布说明中添加提示句，不自动修改或搬运任何文件。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明提示：NFC 留原厂 / 车卡先原系统绑定",
					"【提示型】不改动任何文件，仅记录 NFC 借原厂与车卡提醒",
					"预设 G2（提示型）：分区取舍时 NFC 相关文件建议保留底包原厂；资料未列具体文件清单，不自动搬运。", true,
					map[string]any{
						"extraNotes": "NFC / 卡包提示：跨品牌移植建议保留目标机原厂 NFC 相关文件；车卡需先在原系统绑定后再云端同步。",
					}),
			},
		},
		{
			ID:             "G3",
			Category:       "G",
			CategoryLabel:  "G. 单功能移植依赖补齐",
			Title:          "相机/面容修复模块导入预设【提示型】",
			Kind:           PresetKindHint,
			Batch:          1,
			Scenario:       "相机配合指定版本与修复模块、面容导入修复模块等（framework 逐机型 smali 修补不在预设内）。",
			SourceNote:     "来源：资料第五章速查表（资料未给通用文件清单，不预填路径）；未真机验证。",
			Caveat:         "插入外部文件卡占位，由用户自行选择准备好的模块/相机文件与落位路径；未选文件前不自动改动工作树。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardInputExternal, ColInput, "外部文件：导入自备相机 / 面容修复模块",
					"【提示型占位】请手动添加自备修复模块或指定版本相机包",
					"预设 G3（提示型）：用户导入自己准备的模块/相机包并指定落位路径，预设本身不自动改文件。", true,
					map[string]any{
						"files": []map[string]any{},
					}),
			},
		},

		// ==================== H. boot / ramdisk / 老机型 ====================
		{
			ID:             "H1",
			Category:       "H",
			CategoryLabel:  "H. boot / ramdisk / 老机型",
			Title:          "老机型 ramdisk 四件套替换预设",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "老机型跨品牌移植：解包 boot 后替换 ramdisk 里的 init、fstab.qcom、ueventd.rc、default.prop 四件套，再配合 C1 调整机型字段。",
			SourceNote:     "来源：老机型跨品牌移植经验帖；已配合 N8（magiskboot 不支持选项显式提示不静默）；未真机验证。",
			Caveat:         "请先在「Boot 工作室」解包供体与目标 boot.img，再把此卡 targetRoot 指向目标 ramdisk 解包目录、供体目录指向供体 ramdisk 解包目录。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFilePatch, ColModify, "文件补丁：ramdisk 四件套替换（init/fstab.qcom/ueventd.rc/default.prop）",
					"从供体 ramdisk 复制 4 个核心文件到目标 ramdisk",
					"预设 H1：替换 ramdisk 四件套，缺任一文件会明说未命中；建议配合 C1 核对 build.prop 机型字段。", true,
					map[string]any{
						"rules": []map[string]any{
							{"op": "copy_from_donor", "sourcePath": "init", "targetRel": "init"},
							{"op": "copy_from_donor", "sourcePath": "fstab.qcom", "targetRel": "fstab.qcom"},
							{"op": "copy_from_donor", "sourcePath": "ueventd.rc", "targetRel": "ueventd.rc"},
							{"op": "copy_from_donor", "sourcePath": "default.prop", "targetRel": "default.prop"},
						},
					}),
			},
		},
		{
			ID:                "H2",
			Category:          "H",
			CategoryLabel:     "H. boot / ramdisk / 老机型",
			Title:             "fstab system 挂载 ro 改 rw（需设备树 dtbo 修改，暂未自动支持）",
			Kind:              PresetKindHint,
			Batch:             2,
			Scenario:          "小米4C 移植例：设备树（dtbo）里 /firmware/android/fstab/system 挂载标志 ro 改 rw，让首次开机 init 能 restorecon 写标签。",
			SourceNote:        "来源：小米4C 移植经验帖；源码核实结论：/firmware/android/fstab/system 位于二进制设备树（dtb/dtbo），现有 fstab 卡仅扫描修改工作树文本 fstab.* 文件，无法改写二进制 DTB，因此不假装能自动改。",
			Caveat:            "已核实落点在设备树（dtbo）而非工作树文本 fstab；当前暂不支持自动反编译/重编译 dtbo，请使用 dtc 手工处理。",
			VerifiedStatus:    "unverified_on_device",
			Available:         false,
			UnavailableReason: "源码核实：/firmware/android/fstab/system 位于二进制设备树（dtbo），现有 fstab 卡仅支持文本 fstab.*，暂未接入 dtc 编译链，不假装可改。",
			Cards:             []Card{},
		},
		{
			ID:             "H3",
			Category:       "H",
			CategoryLabel:  "H. boot / ramdisk / 老机型",
			Title:          "全分区转 EROFS 时 vendor_boot fstab 保留 ext4 回退行检查",
			Kind:           PresetKindCheck,
			Batch:          1,
			Scenario:       "全分区转 EROFS 时，确认 vendor_boot 内的 fstab 仍保留 ext4 回退行。",
			SourceNote:     "来源：资料第十章（资料未给回退行逐字内容，不自动生成猜测行）；未真机验证。",
			Caveat:         "仅检查 fstab 中 EROFS 挂载点是否具备同挂载点的 ext4 回退行；缺失时在结果摘要明说缺失挂载点，由用户自行确认补充。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyFstab, ColModify, "fstab 检查：确认 EROFS 挂载点保留 ext4 回退行",
					"只检查不编造回退行；缺失时在摘要逐项明说",
					"预设 H3：检查 vendor_boot 等目录中 fstab 的 EROFS 挂载点是否存在 ext4 回退行。", true,
					map[string]any{
						"disableAvb":             false,
						"disableEnc":             false,
						"convertFs":              "none",
						"checkErofsExt4Fallback": true,
					}),
			},
		},
		{
			ID:             "H4",
			Category:       "H",
			CategoryLabel:  "H. boot / ramdisk / 老机型",
			Title:          "boot 无 ramdisk 时 Magisk Recovery Mode 修补提示",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "步步高 S1W 等老机型：当 boot.img 不含 ramdisk 时，Magisk 需改走 Recovery Mode 修补路线。",
			SourceNote:     "来源：步步高 S1W 移植经验帖；复用现有 Root 注入卡并增加无 ramdisk 自动检测提示；未真机验证。",
			Caveat:         "执行 Root 注入卡时若检测到所选 boot.img 无 ramdisk 且未勾选 Recovery Mode，会在摘要与警告中明确提示。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyRoot, ColModify, "Root 注入：Magisk（含无 ramdisk Recovery Mode 检测提示）",
					"检测到 boot 无 ramdisk 时自动提示切换 Recovery Mode",
					"预设 H4：复用现有 Magisk 离线注入，检测 boot 无 ramdisk 时明确提醒开启 Recovery Mode。", true,
					map[string]any{
						"provider":           "magisk",
						"recoveryMode":       true,
						"warnIfNoRamdisk":    true,
						"preserveSize":       true,
						"keepVerity":         false,
						"keepForceEncrypt":   false,
					}),
			},
		},

		// ==================== I. 发布 / 导出 / 保底 ====================
		{
			ID:             "I1",
			Category:       "I",
			CategoryLabel:  "I. 发布 / 导出 / 保底",
			Title:          "发布说明模板预设（第八章完整字段 + 硬件点亮清单）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "移植包社区发布纪律：完整列出供体/目标/底包版本、刷法命令与是否清数据、硬件点亮与已知问题、不修项、回退救砖方法及 SELinux 状态。",
			SourceNote:     "来源：资料第八章发布模板规范；复用现有发布说明卡；未真机验证。",
			Caveat:         "仅勾选为「异常」或手写的已知问题会出现在已知问题段，未勾项不会混入。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明生成：完整社区发布模板",
					"预填第八章全部字段与 8 项硬件点亮清单",
					"预设 I1：发布前请逐项核对供体/目标/底包版本、SELinux 状态与实测硬件清单。", true,
					map[string]any{
						"selinuxMode":  "Permissive（请按实际修改为 Enforcing / Permissive）",
						"flashSteps":   "1. 确认目标机已解锁 Bootloader 且当前底包版本匹配\n2. 进入 fastboot 执行 flash_all.bat（或按需清数据 fastboot -w）\n3. 重启首次开机耐心等待",
						"rollbackNote": "无法开机时进入 fastboot 刷回原厂对应分区镜像（A/B 机型可先尝试 fastboot set_active 切回原槽位）",
						"wontFix":      "官方 OTA 不可用（无厂商 release-key 签名）",
						"checklist": []map[string]any{
							{"key": "fingerprint", "label": "指纹识别", "status": "untested"},
							{"key": "camera", "label": "相机与录像", "status": "untested"},
							{"key": "display", "label": "屏幕亮度与刷新率", "status": "untested"},
							{"key": "audio", "label": "音频 / 扬声器 / 通话", "status": "untested"},
							{"key": "sensors", "label": "传感器（陀螺仪/光感/距离）", "status": "untested"},
							{"key": "connectivity", "label": "基带 / Wi-Fi / 蓝牙", "status": "untested"},
							{"key": "battery", "label": "续航 / 快充 / 温控", "status": "untested"},
							{"key": "nfc", "label": "NFC / 红外 / 震动", "status": "untested"},
						},
					}),
			},
		},
		{
			ID:             "I2",
			Category:       "I",
			CategoryLabel:  "I. 发布 / 导出 / 保底",
			Title:          "非活动槽保底导出预设（A/B 安全刷写与回滚脚本）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "A/B 设备保底刷入：只写入非当前活动槽、保留原厂工作槽，新槽启动失败可切回原槽。",
			SourceNote:     "来源：A/B 保底设计思路与现有 flash_inactive_slot 脚本（资料中「misc 偏移 0x800 的 32 字节 BCAB 记录」为荣耀个案记录，不作全机型通用承诺）；预设不包含假回锁利用本身；未真机验证。",
			Caveat:         "super 分区在 A/B 槽间共享，刷入 super 前仍须自行备份原厂 super；回滚脚本已随导出目录一并生成。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputExportFastboot, ColOutput, "导出线刷包：A/B 非活动槽保底脚本",
					"生成 flash_inactive_slot.bat/.sh 与 rollback_original.bat/.sh",
					"预设 I2：仅借 A/B 非活动槽保底思路（不含假回锁利用）。注：资料提及 misc 0x800 32 字节 BCAB 记录系荣耀个案，不作通用承诺。", true,
					map[string]any{
						"inactiveSlotSafe": true,
					}),
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明：A/B 非活动槽回滚指引",
					"附带非活动槽切回原槽方法与共享 super 备份提醒",
					"预设 I2：非活动槽回滚说明。", true,
					map[string]any{
						"rollbackNote": "若非活动槽启动失败，进入 fastboot 执行 fastboot set_active <原活动槽 a/b> 切回原厂槽位；若刷写了共享的 super.img，请配合 backup_images/ 中的原厂备份执行 rollback_original.bat。",
					}),
			},
		},
		{
			ID:             "I3",
			Category:       "I",
			CategoryLabel:  "I. 发布 / 导出 / 保底",
			Title:          "免熔断五镜像替换预设（导出阶段镜像替换）",
			Kind:           PresetKindExecute,
			Batch:          2,
			Scenario:       "一加平板2 Pro 案例：从旧版包解包目录提取 xbl.img、abl.img、xbl_config.img、xbl_ramdump.img、engineering_cdt.img 五个镜像，替换导出线刷目录中的同名镜像。",
			SourceNote:     "来源：一加平板2 Pro 经验帖（原帖称更新后可进 fastboot 且不熔断；已熔断机型不能借此降级，风险与回滚原帖未写，请自行评估）；未真机验证。",
			Caveat:         "作用于线刷导出阶段（N14），非分区工作树；请指定旧版包解包目录；五个镜像缺任一个都会明确报缺且不报整体成功。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputExportFastboot, ColOutput, "导出线刷包：免熔断五镜像替换（导出阶段）",
					"需指定旧版包解包目录，缺任一镜像即报缺不报成功",
					"预设 I3：替换 xbl.img、abl.img、xbl_config.img、xbl_ramdump.img、engineering_cdt.img。已熔断机型不能借此降级，风险与回滚原帖未写。", true,
					map[string]any{
						"replaceImagesDir": "",
						"replaceImageNames": []string{
							"xbl.img",
							"abl.img",
							"xbl_config.img",
							"xbl_ramdump.img",
							"engineering_cdt.img",
						},
					}),
			},
		},
		{
			ID:             "I4",
			Category:       "I",
			CategoryLabel:  "I. 发布 / 导出 / 保底",
			Title:          "DSU 先验证预设（不动原系统，先试跑）",
			Kind:           PresetKindExecute,
			Batch:          1,
			Scenario:       "4.19 老内核跑 ColorOS17 等高风险移植前，先导出 DSU 包在用户态试跑验证，不动原系统、可随时退出。",
			SourceNote:     "来源：4.19 老内核 DSU 验证经验帖；复用现有 DSU 导出；未真机验证。",
			Caveat:         "前提：已解锁 Bootloader + Root + 设备支持 DSU、关闭 AVB 校验、SELinux 宽容；BPF 等高级功能可能降级。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputExportDSU, ColOutput, "导出 DSU 包：先验证再正式移植",
					"导出 DSU 动态系统更新 zip（不动原系统、可随时退出）",
					"预设 I4：DSU 试跑验证，先确认能否点亮再决定是否正式刷入。", true,
					map[string]any{}),
				presetCard(CardOutputReleaseNotes, ColOutput, "发布说明：DSU 验证前提与功能降级说明",
					"明确列出 DSU 使用前提与 BPF 等降级项",
					"预设 I4：DSU 使用前提与妥协说明。", true,
					map[string]any{
						"extraNotes": "DSU 先验证前提：设备已解锁 Bootloader、具备 Root 且支持 DSU，已关闭 AVB 校验、SELinux 处于 Permissive；老内核环境下 BPF 等高级特性可能降级，重启即可随时退出恢复原系统。",
					}),
			},
		},

		// ==================== J. 已有卡片的预填型预设 ====================
		{
			ID:             "J1",
			Category:       "J",
			CategoryLabel:  "J. 已有卡片预填",
			Title:          "强开 ADB 预设（复用现有强开 ADB 卡）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "调试开机日志时复用现有强开 ADB 卡，预填模式选择（ColorOS / 澎湃 eng prop / Recovery prop.default / 无损模块）。",
			SourceNote:     "来源：复用 OmniForge 现有强开 ADB 卡片；init 强开 ADB 逐行改法收集侧为「未找到」，本预设不编造未找到的操作细节；未真机验证。",
			Caveat:         "仅作调试用途，正式发包前请关闭或移除。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyForceADB, ColModify, "强开 ADB（调试专用）",
					"复用现有强开 ADB 卡（可切换 ColorOS / 澎湃 / ramdisk 模式）",
					"预设 J1：仅预填现有卡片模式，不包含未核实的 init 逐行改法。", true,
					map[string]any{
						"presetId":       "coloros_15_16",
						"exportAsModule": true,
					}),
			},
		},
		{
			ID:             "J2",
			Category:       "J",
			CategoryLabel:  "J. 已有卡片预填",
			Title:          "Root 注入预设（Magisk / KernelSU / APatch）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "离线为 boot/init_boot 注入 Magisk / KernelSU / APatch（含无 ramdisk 检测提示 H4）。",
			SourceNote:     "来源：复用 OmniForge 现有离线 Root 注入卡片；未真机验证。",
			Caveat:         "插入后请选择本地 boot/init_boot 镜像与对应 Root 载荷包。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyRoot, ColModify, "Root 注入（Magisk / KernelSU / APatch）",
					"复用离线 Root 注入，含无 ramdisk 提示（H4）",
					"预设 J2：支持切换 Magisk / KernelSU / APatch 引擎。", true,
					map[string]any{
						"provider":        "magisk",
						"warnIfNoRamdisk": true,
						"preserveSize":    true,
					}),
			},
		},
		{
			ID:             "J3",
			Category:       "J",
			CategoryLabel:  "J. 已有卡片预填",
			Title:          "Debloat 精简预设入口（复用现有 YAML 清单）",
			Kind:           PresetKindPrefill,
			Batch:          1,
			Scenario:       "引用 OmniForge 已有 debloat-presets/ YAML 清单，在移植看板中直接精简预装应用（默认无损模块，可切直接删除）。",
			SourceNote:     "来源：复用 OmniForge 现有 debloat YAML 预设机制（不另起一套格式）；未真机验证。",
			Caveat:         "插入后在卡片详情中选择已有精简方案或勾选待移除路径。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardModifyDebloat, ColModify, "应用精简 (Debloat · 引用已有 YAML 方案)",
					"默认导出无损精简模块，可切换直接删除并走快照",
					"预设 J3：直接复用 <dataRoot>/debloat-presets/ 已有 YAML 清单。", true,
					map[string]any{
						"mode":    "module",
						"targets": []string{},
					}),
			},
		},
		{
			ID:             "J4",
			Category:       "J",
			CategoryLabel:  "J. 已有卡片预填",
			Title:          "配方分享预设（导出填备注 + 导入审阅脚本警告）",
			Kind:           PresetKindHint,
			Batch:          1,
			Scenario:       "将当前移植看板导出为不含固件与本机路径的便携配方分享给他人，每张卡写清适配原因；导入他人配方时在 diff 预览中强制审阅脚本卡命令内容。",
			SourceNote:     "来源：资料配方分享规范 + 审计 N9 安全项；未真机验证。",
			Caveat:         "点击看板顶部「导出 / 导入配方」即可使用；含启用脚本卡的配方在导入预览中会强制展开命令文本并要求确认。",
			VerifiedStatus: "unverified_on_device",
			Available:      true,
			Cards: []Card{
				presetCard(CardOutputReleaseNotes, ColOutput, "配方分享备注提醒",
					"导出配方前请在各卡片备注写明配置原因，便于他人复用",
					"预设 J4：分享配方不包含固件与本机路径；导入含脚本卡的配方时会在 diff 预览明示完整命令（N9）。", true,
					map[string]any{
						"extraNotes": "配方分享提示：本看板可通过「导出/导入配方」生成便携分享码（不含固件与本机绝对路径），请为每张关键卡片补充配置原因备注。",
					}),
			},
		},
	}
}

// FindBuiltinPortingPreset resolves a preset by its primary ID or any alias (e.g. "B3" -> "F1").
func FindBuiltinPortingPreset(id string) (PortingPreset, bool) {
	needle := strings.TrimSpace(id)
	if needle == "" {
		return PortingPreset{}, false
	}
	for _, p := range BuiltinPortingPresets() {
		if strings.EqualFold(p.ID, needle) {
			return p, true
		}
		for _, alias := range p.AliasIDs {
			if strings.EqualFold(alias, needle) {
				return p, true
			}
		}
	}
	return PortingPreset{}, false
}

// ApplyPresetsToBoard clones and appends the selected presets' cards into board.
// Every inserted card remains fully editable, reorderable, and removable.
// Unavailable presets are skipped with an explicit warning (never silently dropped).
func ApplyPresetsToBoard(board Board, presetIDs []string) PresetApplyResult {
	NormalizeBoard(&board)
	seen := make(map[string]bool)
	var appliedIDs []string
	var insertedCardIDs []string
	var warnings []string

	for _, rawID := range presetIDs {
		p, ok := FindBuiltinPortingPreset(rawID)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("未找到预设 %q，已跳过。", rawID))
			continue
		}
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		if !p.Available {
			reason := strings.TrimSpace(p.UnavailableReason)
			if reason == "" {
				reason = "前置引擎能力尚未就绪"
			}
			warnings = append(warnings, fmt.Sprintf("预设 %s（%s）当前不可用：%s", p.ID, p.Title, reason))
			continue
		}
		cloned := cloneCardsWithFreshIDs(p.Cards)
		for _, c := range cloned {
			if c.Config == nil {
				c.Config = map[string]any{}
			}
			c.Config["portingPresetId"] = p.ID
			c.Config["portingPresetTitle"] = p.Title
			board.Cards = append(board.Cards, c)
			insertedCardIDs = append(insertedCardIDs, c.ID)
		}
		appliedIDs = append(appliedIDs, p.ID)
	}
	NormalizeBoard(&board)

	summary := fmt.Sprintf("已插入 %d 条预设（共 %d 张可编辑卡片）", len(appliedIDs), len(insertedCardIDs))
	if len(warnings) > 0 {
		summary += fmt.Sprintf("；另有 %d 条提示：%s", len(warnings), strings.Join(warnings, "；"))
	}
	return PresetApplyResult{
		Board:           board,
		AppliedIDs:      appliedIDs,
		InsertedCardIDs: insertedCardIDs,
		Warnings:        warnings,
		Summary:         summary,
	}
}
