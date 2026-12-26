package porting

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// HardwareCheckItem represents one hardware bring-up checklist entry for the release notes card.
type HardwareCheckItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"` // "ok" | "warn" | "untested"
	Note   string `json:"note,omitempty"`
}

// DefaultHardwareChecklist returns the standard ROM porting bring-up hardware checklist.
func DefaultHardwareChecklist() []HardwareCheckItem {
	return []HardwareCheckItem{
		{Key: "fingerprint", Label: "指纹识别", Status: "untested"},
		{Key: "camera", Label: "相机与录像", Status: "untested"},
		{Key: "display", Label: "屏幕亮度与刷新率", Status: "untested"},
		{Key: "audio", Label: "音频 / 扬声器 / 通话", Status: "untested"},
		{Key: "sensors", Label: "传感器（陀螺仪/光感/距离）", Status: "untested"},
		{Key: "connectivity", Label: "基带 / Wi-Fi / 蓝牙", Status: "untested"},
		{Key: "battery", Label: "续航 / 快充 / 温控", Status: "untested"},
		{Key: "nfc", Label: "NFC / 红外 / 震动", Status: "untested"},
	}
}

func defaultTemplateTitle(pt PortType) string {
	switch pt {
	case PortSameBrand:
		return "同品牌跨机型移植看板"
	case PortCrossBrand:
		return "跨品牌官改移植看板"
	case PortGSI:
		return "GSI 通刷移植看板"
	default:
		return "空白移植看板"
	}
}

// NewBoardFromTemplate constructs a starter Kanban board for one of the four initial templates
// (Spec Section 5). Once created, it behaves identically to any custom board.
func NewBoardFromTemplate(portType PortType, name string) Board {
	if !IsValidPortType(portType) {
		portType = PortBlank
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = defaultTemplateTitle(portType)
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	board := Board{
		SchemaVersion: CurrentSchemaVersion,
		ID:            NewID("board"),
		Name:          trimmed,
		PortType:      portType,
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
		Cards:         []Card{},
	}

	makeCard := func(t CardType, col ColumnID, subtitle, note string, cfg map[string]any, status CardStatus) Card {
		c := NewCard(t, col)
		c.Subtitle = subtitle
		c.Note = note
		if cfg != nil {
			c.Config = cfg
		}
		if status != "" {
			c.Status = status
		}
		return c
	}

	releaseNotesCard := func() Card {
		return makeCard(
			CardOutputReleaseNotes,
			ColOutput,
			"勾选硬件点亮状态并一键生成社区发布说明",
			"",
			map[string]any{
				"checklist":   DefaultHardwareChecklist(),
				"knownIssues": "",
				"extraNotes":  "",
			},
			StatusConfigured,
		)
	}

	switch portType {
	case PortSameBrand:
		board.Cards = []Card{
			makeCard(CardInputDonor, ColInput, "请选择供体机型固件包（payload / super / 线刷 / 卡刷）", "", map[string]any{"role": "donor"}, StatusUnconfigured),
			makeCard(CardInputBase, ColInput, "请选择目标机型官方底包", "", map[string]any{"role": "base"}, StatusUnconfigured),
			makeCard(CardDecisionPartitions, ColDecision, "默认策略：系统分区取供体，vendor/odm/boot 留目标", "同品牌移植通常保留目标底包的 vendor/odm/boot 与基带分区", map[string]any{"strategy": "same_brand_default"}, StatusConfigured),
			makeCard(CardDecisionProps, ColDecision, "默认规则：机型标识取目标，系统版本与特性取供体", "", map[string]any{"rule": "default"}, StatusConfigured),
			makeCard(CardDecisionFeatures, ColDecision, "对比供体与目标 XML 特性开关差异", "", map[string]any{}, StatusUnconfigured),
			makeCard(CardOutputSuper, ColOutput, "按目标底包分区表重组 super.img", "", map[string]any{"sparse": true}, StatusConfigured),
			makeCard(CardOutputAVB, ColOutput, "AVB 重签（保持默认或按需调整 flags）", "", map[string]any{"mode": "vbmeta", "flags": "keep"}, StatusConfigured),
			makeCard(CardOutputExportFastboot, ColOutput, "导出可刷入的线刷脚本目录", "", map[string]any{}, StatusConfigured),
			releaseNotesCard(),
		}

	case PortCrossBrand:
		board.Cards = []Card{
			makeCard(CardInputDonor, ColInput, "请选择供体系统固件包", "", map[string]any{"role": "donor"}, StatusUnconfigured),
			makeCard(CardInputBase, ColInput, "请选择目标机型官方底包", "", map[string]any{"role": "base"}, StatusUnconfigured),
			makeCard(CardDecisionPartitions, ColDecision, "跨品牌策略：系统分区取供体，底层硬件分区留目标", "", map[string]any{"strategy": "cross_brand_default"}, StatusConfigured),
			makeCard(CardDecisionProps, ColDecision, "默认规则：机型标识取目标，系统版本取供体", "", map[string]any{"rule": "default"}, StatusConfigured),
			makeCard(CardModifyFstab, ColModify, "检查并对齐挂载点，默认关闭 AVB 校验标志", "跨品牌底包 fstab 常需去 avb / 按需调整文件系统类型", map[string]any{"disableAvb": true, "disableEnc": false, "convertFs": ""}, StatusConfigured),
			makeCard(CardModifyVintf, ColModify, "对照 manifest / compatibility matrix 并补齐缺失 HAL", "", map[string]any{"mergeMissingHals": true, "relaxMatrix": false}, StatusConfigured),
			makeCard(CardModifyFilePatch, ColModify, "添加 overlay、框架适配与机型配置文件补丁", "跨品牌官改可在此放入 overlay APK、audio/display XML 等补丁规则", map[string]any{"rules": []FilePatchRule{}}, StatusUnconfigured),
			makeCard(CardModifySELinux, ColModify, "默认开启 permissive 便于首次点亮排查", "首次点亮稳定后再按 audit 日志收紧 SELinux 策略", map[string]any{"permissive": true}, StatusConfigured),
			makeCard(CardOutputSuper, ColOutput, "按目标底包分区表重组 super.img", "", map[string]any{"sparse": true}, StatusConfigured),
			makeCard(CardOutputAVB, ColOutput, "AVB 重签（按需设置 vbmeta flags）", "", map[string]any{"mode": "vbmeta", "flags": "keep"}, StatusConfigured),
			makeCard(CardOutputExportFastboot, ColOutput, "导出线刷包目录", "", map[string]any{}, StatusConfigured),
			releaseNotesCard(),
		}

	case PortGSI:
		board.Cards = []Card{
			makeCard(CardInputBase, ColInput, "请选择目标机型官方底包", "", map[string]any{"role": "base"}, StatusUnconfigured),
			makeCard(CardInputGSI, ColInput, "请选择单个 GSI system.img 镜像", "", map[string]any{"role": "gsi"}, StatusUnconfigured),
			makeCard(CardDecisionPartitions, ColDecision, "GSI 策略：system 取 GSI，必要时删减冗余分区腾出 super 空间", "若 super 空间吃紧，可将 product / system_ext 中可替代项设为不用", map[string]any{"strategy": "gsi_default"}, StatusConfigured),
			makeCard(CardDecisionProps, ColDecision, "合并关键显示、密度与音频相关 prop", "", map[string]any{"rule": "default"}, StatusConfigured),
			makeCard(CardModifyFilePatch, ColModify, "phh 类 GSI 适配清单（overlay / 亮度 / 音频 / 传感器）", "常见 GSI 适配项：自动亮度 overlay、VoLTE/IMS、耳机与蓝牙音频路径、屏下指纹补丁", map[string]any{"rules": []FilePatchRule{}}, StatusUnconfigured),
			makeCard(CardOutputAVB, ColOutput, "GSI 推荐关闭 verity / verification（flags=3）", "vbmeta flags=3（disable-verity + disable-verification）", map[string]any{"mode": "vbmeta", "flags": "3"}, StatusConfigured),
			makeCard(CardOutputExportImages, ColOutput, "导出修改后的分区镜像（system / vbmeta 等）", "", map[string]any{}, StatusConfigured),
			releaseNotesCard(),
		}

	default:
		// PortBlank: empty 4 columns
	}

	NormalizeBoard(&board)
	return board
}

// PortTypeLabel returns the Chinese display label for a PortType.
func PortTypeLabel(pt PortType) string {
	switch pt {
	case PortSameBrand:
		return "同品牌跨机型"
	case PortCrossBrand:
		return "跨品牌官改"
	case PortGSI:
		return "GSI 通刷"
	default:
		return "自定义 / 空白"
	}
}

// RenderReleaseNotesMarkdown formats a community/CoolApk-ready release post from the board
// metadata and the output_release_notes card configuration (hardware bring-up checklist + known issues).
func RenderReleaseNotesMarkdown(board Board, card Card) string {
	var checklist []HardwareCheckItem
	if raw, ok := card.Config["checklist"]; ok && raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(b, &checklist)
		}
	}
	if len(checklist) == 0 {
		checklist = DefaultHardwareChecklist()
	}

	strVal := func(k string) string {
		if card.Config == nil {
			return ""
		}
		v, ok := card.Config[k]
		if !ok || v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}

	donor := strVal("donorModel")
	if donor == "" {
		donor = strings.TrimSpace(board.DonorModel)
	}
	if donor == "" {
		donor = "未填写"
	}
	target := strVal("targetModel")
	if target == "" {
		target = strings.TrimSpace(board.TargetModel)
	}
	if target == "" {
		target = "未填写"
	}
	author := strVal("author")
	if author == "" {
		author = strings.TrimSpace(board.Author)
	}
	knownIssues := strVal("knownIssues")
	extraNotes := strVal("extraNotes")

	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s\n\n", board.Name)
	fmt.Fprintf(&sb, "- 移植类型：%s\n", PortTypeLabel(board.PortType))
	fmt.Fprintf(&sb, "- 供体系统：%s\n", donor)
	fmt.Fprintf(&sb, "- 目标机型：%s\n", target)
	if author != "" {
		fmt.Fprintf(&sb, "- 制作 / 配方作者：%s（v%d）\n", author, max(1, board.Version))
	} else {
		fmt.Fprintf(&sb, "- 配方版本：v%d\n", max(1, board.Version))
	}
	fmt.Fprintf(&sb, "- 生成日期：%s\n\n", time.Now().Format("2006-01-02"))

	sb.WriteString("## 硬件点亮状态\n\n")
	okCnt, warnCnt, untCnt := 0, 0, 0
	for _, item := range checklist {
		icon := "⬜ 未测"
		switch item.Status {
		case "ok":
			icon = "✅ 正常"
			okCnt++
		case "warn":
			icon = "⚠️ 异常"
			warnCnt++
		default:
			untCnt++
		}
		if strings.TrimSpace(item.Note) != "" {
			fmt.Fprintf(&sb, "- %s：%s（%s）\n", item.Label, icon, strings.TrimSpace(item.Note))
		} else {
			fmt.Fprintf(&sb, "- %s：%s\n", item.Label, icon)
		}
	}
	fmt.Fprintf(&sb, "\n> 统计：正常 %d 项 · 异常 %d 项 · 未测 %d 项\n\n", okCnt, warnCnt, untCnt)

	sb.WriteString("## 已知问题\n\n")
	if knownIssues != "" {
		for _, line := range strings.Split(knownIssues, "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "*") {
				sb.WriteString(t + "\n")
			} else {
				sb.WriteString("- " + t + "\n")
			}
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("- 暂无记录\n\n")
	}

	if len(board.ChangeLog) > 0 {
		sb.WriteString("## 配方变更记录\n\n")
		for _, entry := range board.ChangeLog {
			if t := strings.TrimSpace(entry); t != "" {
				sb.WriteString("- " + t + "\n")
			}
		}
		sb.WriteString("\n")
	}

	if extraNotes != "" {
		sb.WriteString("## 补充说明\n\n")
		sb.WriteString(extraNotes + "\n\n")
	}

	sb.WriteString("## 刷机提醒\n\n")
	sb.WriteString("- 刷入前请完整备份个人数据与原机官方分区（尤其是 persist / efs / boot / vbmeta）。\n")
	sb.WriteString("- 本移植流程由 OmniForge 可视化移植看板编排生成，刷机风险由使用者自行承担。\n")
	return sb.String()
}
