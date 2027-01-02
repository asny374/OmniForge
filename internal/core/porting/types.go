// Package porting implements the pure-Go domain model, card catalog, board persistence,
// recipe portability, and snapshot metadata for OmniForge's visual ROM porting Kanban board.
package porting

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

const CurrentSchemaVersion = 1

type ColumnID string

const (
	ColInput    ColumnID = "input"
	ColDecision ColumnID = "decision"
	ColModify   ColumnID = "modify"
	ColOutput   ColumnID = "output"
)

// ColumnOrder defines the canonical execution and visual order of the four Kanban columns.
var ColumnOrder = []ColumnID{ColInput, ColDecision, ColModify, ColOutput}

type PortType string

const (
	PortSameBrand  PortType = "same_brand"
	PortCrossBrand PortType = "cross_brand"
	PortGSI        PortType = "gsi"
	PortBlank      PortType = "blank"
)

type CardStatus string

const (
	StatusUnconfigured CardStatus = "unconfigured"
	StatusConfigured   CardStatus = "configured"
	StatusRunning      CardStatus = "running"
	StatusSucceeded    CardStatus = "succeeded"
	StatusFailed       CardStatus = "failed"
	StatusSkipped      CardStatus = "skipped"
)

type CardType string

const (
	// Input column
	CardInputDonor    CardType = "input_donor"
	CardInputBase     CardType = "input_base"
	CardInputGSI      CardType = "input_gsi"
	CardInputProject  CardType = "input_project"
	CardInputExternal CardType = "input_external"

	// Decision column
	CardDecisionPartitions CardType = "decision_partitions"
	CardDecisionProps      CardType = "decision_props"
	CardDecisionFeatures   CardType = "decision_features"

	// Modify column
	CardModifyFilePatch CardType = "modify_file_patch"
	CardModifyFstab     CardType = "modify_fstab"
	CardModifyVintf     CardType = "modify_vintf"
	CardModifySELinux   CardType = "modify_selinux"
	CardModifyForceADB  CardType = "modify_force_adb"
	CardModifyDebloat   CardType = "modify_debloat"
	CardModifyRoot      CardType = "modify_root"
	CardModifyScript    CardType = "modify_script"

	// Output column
	CardOutputSuper          CardType = "output_super"
	CardOutputAVB            CardType = "output_avb"
	CardOutputExportFastboot CardType = "output_export_fastboot"
	CardOutputExportRecovery CardType = "output_export_recovery"
	CardOutputExportDSU      CardType = "output_export_dsu"
	CardOutputExportImages   CardType = "output_export_images"
	CardOutputReleaseNotes   CardType = "output_release_notes"
)

// CatalogEntry describes a built-in card type in the porting Kanban board.
type CatalogEntry struct {
	Type          CardType `json:"type"`
	DefaultColumn ColumnID `json:"defaultColumn"`
	Title         string   `json:"title"`
	ShortDesc     string   `json:"shortDesc"`
	SchemeStep    string   `json:"schemeStep,omitempty"`
}

// CardRunSummary records the outcome of the latest execution of a card.
type CardRunSummary struct {
	TaskID       string   `json:"taskId,omitempty"`
	StartedAt    string   `json:"startedAt,omitempty"`
	FinishedAt   string   `json:"finishedAt,omitempty"`
	ElapsedMs    int64    `json:"elapsedMs,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	ErrorMessage string   `json:"errorMessage,omitempty"`
	ErrorCode    string   `json:"errorCode,omitempty"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
	MissedRules  []string `json:"missedRules,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	OutputPaths  []string `json:"outputPaths,omitempty"`
}

// Card is one draggable, individually runnable/skippable step on the Kanban board.
type Card struct {
	ID         string          `json:"id"`
	Type       CardType        `json:"type"`
	Column     ColumnID        `json:"column"`
	Title      string          `json:"title"`
	Subtitle   string          `json:"subtitle,omitempty"`
	Status     CardStatus      `json:"status"`
	Enabled    bool            `json:"enabled"`
	Note       string          `json:"note,omitempty"`
	Config     map[string]any  `json:"config,omitempty"`
	LastRun    *CardRunSummary `json:"lastRun,omitempty"`
	SnapshotID string          `json:"snapshotId,omitempty"`
}

// BoardRunState tracks active or halted sequential execution state across a board.
type BoardRunState struct {
	Running        bool   `json:"running"`
	CurrentCardID  string `json:"currentCardId,omitempty"`
	FailedCardID   string `json:"failedCardId,omitempty"`
	CompletedCount int    `json:"completedCount"`
	TotalEnabled   int    `json:"totalEnabled"`
	LastRunAt      string `json:"lastRunAt,omitempty"`
	LastMessage    string `json:"lastMessage,omitempty"`
}

// Board represents one complete visual porting Kanban workspace.
type Board struct {
	// Generation distinguishes a new board from a deleted one with the same ID.
	Generation string `json:"generation,omitempty"`
	// Revision serializes file saves, independent of recipe Version and SchemaVersion.
	Revision         uint64         `json:"revision,omitempty"`
	SchemaVersion    int            `json:"schemaVersion"`
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	PortType         PortType       `json:"portType"`
	Author           string         `json:"author,omitempty"`
	Version          int            `json:"version"`
	ChangeLog        []string       `json:"changeLog,omitempty"`
	DonorModel       string         `json:"donorModel,omitempty"`
	TargetModel      string         `json:"targetModel,omitempty"`
	CreatedAt        string         `json:"createdAt"`
	UpdatedAt        string         `json:"updatedAt"`
	Cards            []Card         `json:"cards"`
	RunState         *BoardRunState `json:"runState,omitempty"`
	SuperBudgetBytes int64          `json:"superBudgetBytes,omitempty"`
	SuperUsedBytes   int64          `json:"superUsedBytes,omitempty"`
}

// BuiltinCatalog returns all supported card types ordered by column.
func BuiltinCatalog() []CatalogEntry {
	return []CatalogEntry{
		// Input
		{Type: CardInputDonor, DefaultColumn: ColInput, Title: "导入供体包", ShortDesc: "扫描校验供体固件结构，或直接绑定已解包供体工程目录（需改文件请先在工作台解包）", SchemeStep: "unpack_package"},
		{Type: CardInputBase, DefaultColumn: ColInput, Title: "导入目标底包", ShortDesc: "扫描校验目标机官方底包结构，或直接绑定已解包底包工程目录", SchemeStep: "unpack_package"},
		{Type: CardInputGSI, DefaultColumn: ColInput, Title: "导入 GSI 镜像", ShortDesc: "选择单个 system.img 并读取架构与 A/B 类型", SchemeStep: "unpack_image"},
		{Type: CardInputProject, DefaultColumn: ColInput, Title: "导入已有工程", ShortDesc: "直接复用 OmniForge 已解包的工程与分区工作树", SchemeStep: "extract_context"},
		{Type: CardInputExternal, DefaultColumn: ColInput, Title: "外部文件", ShortDesc: "挂载 overlay 包、补丁 zip 或单文件（.img/.prop/.xml）", SchemeStep: "copy_external"},

		// Decision
		{Type: CardDecisionPartitions, DefaultColumn: ColDecision, Title: "分区取舍", ShortDesc: "供体 vs 目标双栏对照、一键策略与实时 super 空间估算", SchemeStep: "select_partitions"},
		{Type: CardDecisionProps, DefaultColumn: ColDecision, Title: "Prop 合并", ShortDesc: "按文件分组的冲突键双栏勾选、搜索与默认规则套用", SchemeStep: "edit_prop"},
		{Type: CardDecisionFeatures, DefaultColumn: ColDecision, Title: "特性开关", ShortDesc: "供体与目标特性配置差异列表，逐项勾选开关", SchemeStep: "toggle_features"},

		// Modify
		{Type: CardModifyFilePatch, DefaultColumn: ColModify, Title: "文件补丁", ShortDesc: "任意文件替换/编辑/供体复制，改动清单支持单项回滚", SchemeStep: "patch_files"},
		{Type: CardModifyFstab, DefaultColumn: ColModify, Title: "fstab 对齐", ShortDesc: "挂载点对照表与 AVB/加密/文件系统修补", SchemeStep: "patch_fstab"},
		{Type: CardModifyVintf, DefaultColumn: ColModify, Title: "VINTF 处理", ShortDesc: "manifest 与 compatibility matrix 对照和合并选项", SchemeStep: "patch_vintf"},
		{Type: CardModifySELinux, DefaultColumn: ColModify, Title: "SELinux 配置", ShortDesc: "permissive 开关、策略补丁导入与审计日志入口", SchemeStep: "patch_selinux"},
		{Type: CardModifyForceADB, DefaultColumn: ColModify, Title: "强开 ADB（调试专用）", ShortDesc: "ColorOS / 澎湃 eng prop、Recovery prop.default 或无损模块", SchemeStep: "edit_prop"},
		{Type: CardModifyDebloat, DefaultColumn: ColModify, Title: "应用精简 (Debloat)", ShortDesc: "复用现有预装应用精简清单，逐项勾选处理", SchemeStep: "debloat"},
		{Type: CardModifyRoot, DefaultColumn: ColModify, Title: "Root 注入", ShortDesc: "复用现有离线 Root 注入（Magisk / KernelSU / APatch）", SchemeStep: "inject_root"},
		{Type: CardModifyScript, DefaultColumn: ColModify, Title: "自定义脚本 / 命令", ShortDesc: "按序执行自定义批处理并记录日志（风险自担）", SchemeStep: "run_command"},

		// Output
		{Type: CardOutputSuper, DefaultColumn: ColOutput, Title: "Super 重组", ShortDesc: "按目标机分区表重组 super.img，显示各分区与总占用", SchemeStep: "repack_super"},
		{Type: CardOutputAVB, DefaultColumn: ColOutput, Title: "AVB 重签", ShortDesc: "复用现有 AVB 签名（hash / chain / flags）", SchemeStep: "sign_avb"},
		{Type: CardOutputExportFastboot, DefaultColumn: ColOutput, Title: "导出线刷包", ShortDesc: "打包 fastboot 线刷目录（默认刷当前槽，支持 a/b/all 槽位参数）", SchemeStep: "repack_package"},
		{Type: CardOutputExportRecovery, DefaultColumn: ColOutput, Title: "导出卡刷包", ShortDesc: "打包第三方 Recovery（TWRP / OrangeFox）可执行卡刷 zip，官方 Recovery 不支持", SchemeStep: "repack_package"},
		{Type: CardOutputExportDSU, DefaultColumn: ColOutput, Title: "导出 DSU 包", ShortDesc: "打包 DSU 动态系统更新 zip 镜像包", SchemeStep: "export"},
		{Type: CardOutputExportImages, DefaultColumn: ColOutput, Title: "导出分区镜像", ShortDesc: "按命名模板导出修改后的单分区 .img 成品", SchemeStep: "export"},
		{Type: CardOutputReleaseNotes, DefaultColumn: ColOutput, Title: "发布说明生成", ShortDesc: "硬件点亮清单勾选 + 已知问题一键生成社区发布文本", SchemeStep: "release_notes"},
	}
}

// LookupCatalog finds the catalog entry for a CardType.
func LookupCatalog(t CardType) (CatalogEntry, bool) {
	for _, entry := range BuiltinCatalog() {
		if entry.Type == t {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

// IsValidColumn reports whether col is one of the 4 Kanban columns.
func IsValidColumn(col ColumnID) bool {
	switch col {
	case ColInput, ColDecision, ColModify, ColOutput:
		return true
	default:
		return false
	}
}

// IsValidPortType reports whether pt is a known porting type.
func IsValidPortType(pt PortType) bool {
	switch pt {
	case PortSameBrand, PortCrossBrand, PortGSI, PortBlank:
		return true
	default:
		return false
	}
}

// NewID generates a short collision-resistant identifier with prefix.
func NewID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
}

// NewCard constructs a card with sensible defaults from the built-in catalog.
func NewCard(cardType CardType, col ColumnID) Card {
	entry, ok := LookupCatalog(cardType)
	title := string(cardType)
	defaultCol := ColModify
	if ok {
		title = entry.Title
		defaultCol = entry.DefaultColumn
	}
	if !IsValidColumn(col) {
		col = defaultCol
	}
	return Card{
		ID:      NewID("card"),
		Type:    cardType,
		Column:  col,
		Title:   title,
		Status:  StatusUnconfigured,
		Enabled: true,
		Config:  map[string]any{},
	}
}

// NormalizeBoard ensures forward/backward schema compatibility by filling missing defaults
// without rejecting older or partial board/recipe JSON files.
func NormalizeBoard(b *Board) {
	if b == nil {
		return
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	if b.SchemaVersion <= 0 {
		b.SchemaVersion = CurrentSchemaVersion
	}
	if strings.TrimSpace(b.ID) == "" {
		b.ID = NewID("board")
	}
	if strings.TrimSpace(b.Name) == "" {
		b.Name = "未命名移植看板"
	}
	if !IsValidPortType(b.PortType) {
		b.PortType = PortBlank
	}
	if b.Version <= 0 {
		b.Version = 1
	}
	if strings.TrimSpace(b.CreatedAt) == "" {
		b.CreatedAt = now
	}
	if strings.TrimSpace(b.UpdatedAt) == "" {
		b.UpdatedAt = now
	}
	if b.Cards == nil {
		b.Cards = []Card{}
	}
	seenIDs := make(map[string]bool, len(b.Cards))
	for i := range b.Cards {
		c := &b.Cards[i]
		if strings.TrimSpace(c.ID) == "" || seenIDs[c.ID] {
			c.ID = NewID("card")
		}
		seenIDs[c.ID] = true
		entry, ok := LookupCatalog(c.Type)
		if !IsValidColumn(c.Column) {
			if ok {
				c.Column = entry.DefaultColumn
			} else {
				c.Column = ColModify
			}
		}
		if strings.TrimSpace(c.Title) == "" {
			if ok {
				c.Title = entry.Title
			} else {
				c.Title = "未命名卡片"
			}
		}
		if c.Config == nil {
			c.Config = map[string]any{}
		}
		switch c.Status {
		case StatusUnconfigured, StatusConfigured, StatusRunning, StatusSucceeded, StatusFailed, StatusSkipped:
		default:
			if !c.Enabled {
				c.Status = StatusSkipped
			} else {
				c.Status = StatusUnconfigured
			}
		}
		if !c.Enabled && c.Status != StatusRunning {
			c.Status = StatusSkipped
		}
	}
}

// ExecutionOrder returns cards ordered strictly by ColumnOrder × intra-column order.
func (b Board) ExecutionOrder() []Card {
	out := make([]Card, 0, len(b.Cards))
	for _, col := range ColumnOrder {
		for _, c := range b.Cards {
			if c.Column == col {
				out = append(out, c)
			}
		}
	}
	return out
}
