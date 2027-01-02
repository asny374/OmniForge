package porting

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	RecipeFormat    = "omniforge-porting-recipe"
	ShareTextPrefix = "OMNIFORGE-PORT-V1:"
	ShareURIPrefix  = "omniforge://port"
)

// PortingRecipe is a portable, path-free snapshot of a Kanban board or a single card
// that can be shared via JSON file, compact text, link, or QR code (Spec Section 6).
type PortingRecipe struct {
	Format        string   `json:"format"`
	SchemaVersion int      `json:"schemaVersion"`
	LegacySchema  int      `json:"schema_version,omitempty"`
	Kind          string   `json:"kind"` // "board" | "card"
	Name          string   `json:"name"`
	PortType      PortType `json:"portType"`
	Author        string   `json:"author,omitempty"`
	Source        string   `json:"source,omitempty"`     // builtin | user | imported
	SourceHash    string   `json:"sourceHash,omitempty"` // SHA-256 hex of imported recipe JSON
	Version       int      `json:"version"`
	ChangeSummary string   `json:"changeSummary,omitempty"`
	ChangeLog     []string `json:"changeLog,omitempty"`
	DonorModel    string   `json:"donorModel,omitempty"`
	TargetModel   string   `json:"targetModel,omitempty"`
	ExportedAt    string   `json:"exportedAt,omitempty"`
	Cards         []Card   `json:"cards,omitempty"`
	SingleCard    *Card    `json:"singleCard,omitempty"`
}

// RecipeExportResult bundles the sanitized recipe, pretty JSON, compact share text,
// and updated board (with auto-incremented version/changelog when applicable).
type RecipeExportResult struct {
	Recipe    PortingRecipe `json:"recipe"`
	JSON      string        `json:"json"`
	ShareText string        `json:"shareText"`
	Board     *Board        `json:"board,omitempty"`
}

// RecipeScriptWarning explicitly surfaces any custom script card and its command text
// during shared recipe import preview so users review commands before importing or running.
type RecipeScriptWarning struct {
	CardTitle string `json:"cardTitle"`
	Column    string `json:"column"`
	Enabled   bool   `json:"enabled"`
	Command   string `json:"command"`
	WorkDir   string `json:"workDir,omitempty"`
}

// RecipeDiffPreview summarizes changes before importing a shared recipe into the workspace.
type RecipeDiffPreview struct {
	Kind            string                `json:"kind"` // "board" | "card"
	SchemaVersion   int                   `json:"schemaVersion"`
	RecipeName      string                `json:"recipeName"`
	PortType        PortType              `json:"portType"`
	Author          string                `json:"author,omitempty"`
	Version         int                   `json:"version"`
	ChangeSummary   string                `json:"changeSummary,omitempty"`
	ChangeLog       []string              `json:"changeLog,omitempty"`
	DonorModel      string                `json:"donorModel,omitempty"`
	TargetModel     string                `json:"targetModel,omitempty"`
	CardCount       int                   `json:"cardCount"`
	AddedCards      []string              `json:"addedCards"`
	RemovedCards    []string              `json:"removedCards"`
	ModifiedCards   []string              `json:"modifiedCards"`
	OrderChanged    bool                  `json:"orderChanged"`
	PathsToReselect []string              `json:"pathsToReselect"`
	ScriptWarnings  []RecipeScriptWarning `json:"scriptWarnings"`
	Warnings        []string              `json:"warnings"`
}

var localPathConfigKeys = map[string]bool{
	"sourcePath":      true,
	"unpackedRoot":    true,
	"donorRoot":       true,
	"baseRoot":        true,
	"targetRoot":      true,
	"rootDir":         true,
	"workTree":        true,
	"outputDir":       true,
	"bootPath":        true,
	"payloadPath":     true,
	"auxLkmPath":      true,
	"kpToolsPath":     true,
	"superKey":        true,
	"superSourcePath": true,
	"keyPath":         true,
	"keySha256":       true,
	"policyPatchPath": true,
	"imagePaths":      true,
	"inspection":      true,
	"scannedFiles":    true,
	"workDir":         true,
}

// SanitizeCardForRecipe creates a portable deep copy of a Card with all local absolute paths
// and machine-specific runtime snapshots stripped while preserving every rule, decision, and note.
func SanitizeCardForRecipe(c Card) Card {
	out := Card{
		ID:       c.ID,
		Type:     c.Type,
		Column:   c.Column,
		Title:    c.Title,
		Subtitle: c.Subtitle,
		Enabled:  c.Enabled,
		Note:     c.Note,
		Config:   map[string]any{},
	}
	if !c.Enabled {
		out.Status = StatusSkipped
	} else if c.Status == StatusRunning || c.Status == StatusSucceeded || c.Status == StatusFailed {
		out.Status = StatusConfigured
	} else if c.Status != "" {
		out.Status = c.Status
	} else {
		out.Status = StatusUnconfigured
	}

	if c.Config != nil {
		// Deep clone through JSON to avoid sharing nested slices/maps with the live board.
		raw, err := json.Marshal(c.Config)
		if err == nil {
			var cloned map[string]any
			if json.Unmarshal(raw, &cloned) == nil && cloned != nil {
				out.Config = cloned
			}
		}
	}

	hadLocalPath := false
	for k, v := range out.Config {
		if localPathConfigKeys[k] {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				hadLocalPath = true
			} else if v != nil {
				hadLocalPath = true
			}
			delete(out.Config, k)
		}
	}

	// Sanitize external file lists (both UI key "files" and legacy/alias "externalFiles"):
	// clear local absolute paths while preserving basename hints and target paths.
	for _, extKey := range []string{"files", "externalFiles"} {
		if extRaw, ok := out.Config[extKey]; ok {
			if list, ok := extRaw.([]any); ok {
				cleaned := make([]any, 0, len(list))
				for _, item := range list {
					m, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
						if _, exists := m["originalFileName"]; !exists {
							m["originalFileName"] = baseNameAnySlash(p)
						}
						m["path"] = ""
						m["needsReselect"] = true
						hadLocalPath = true
					}
					cleaned = append(cleaned, m)
				}
				out.Config[extKey] = cleaned
			}
		}
	}

	// Sanitize file patch rules: clear local external sourcePath while preserving targetRel/text rules.
	if rulesRaw, ok := out.Config["rules"]; ok {
		if list, ok := rulesRaw.([]any); ok {
			for _, item := range list {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if op, _ := m["op"].(string); op == "copy_external" {
					if sp, _ := m["sourcePath"].(string); strings.TrimSpace(sp) != "" {
						m["sourceHint"] = baseNameAnySlash(sp)
						m["sourcePath"] = ""
						hadLocalPath = true
					}
				}
			}
		}
	}

	// REQ-09: Strip any local absolute paths embedded in release-notes fields (both string and []any, including legacy keys).
	if out.Type == CardOutputReleaseNotes {
		for _, k := range []string{
			"donorVersion", "donorModel", "targetVersion", "targetModel",
			"baseVersion", "requiredBaseVersion", "generatedText", "extraNotes",
		} {
			if s, ok := out.Config[k].(string); ok && strings.TrimSpace(s) != "" {
				out.Config[k] = StripLocalPaths(s)
			}
		}
		for _, k := range []string{
			"flashCommands", "flashSteps", "knownIssues", "wontFix",
			"rollbackSteps", "rollbackNote", "changelog",
		} {
			switch rawVal := out.Config[k].(type) {
			case string:
				if strings.TrimSpace(rawVal) != "" {
					out.Config[k] = StripLocalPaths(rawVal)
				}
			case []any:
				cleaned := make([]any, 0, len(rawVal))
				for _, item := range rawVal {
					if s, ok := item.(string); ok {
						cleaned = append(cleaned, StripLocalPaths(s))
					} else {
						cleaned = append(cleaned, item)
					}
				}
				out.Config[k] = cleaned
			}
		}
	}

	// Clear generated runtime release text if checklist is present so re-import can regenerate cleanly,
	// while keeping knownIssues/checklist/extraNotes.
	if hadLocalPath && strings.HasPrefix(string(out.Type), "input_") {
		out.Status = StatusUnconfigured
		out.Subtitle = "导入自配方：请重新选择本地固件或工程路径"
	}

	return out
}

func baseNameAnySlash(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		return s[idx+1:]
	}
	return filepath.Base(s)
}

// BuildBoardRecipe produces a portable board recipe and returns the updated board metadata
// (auto-incrementing Version and appending ChangeLog when changeSummary is provided).
func BuildBoardRecipe(b Board, author, changeSummary string) (PortingRecipe, Board) {
	NormalizeBoard(&b)
	trimmedAuthor := strings.TrimSpace(author)
	trimmedSummary := strings.TrimSpace(changeSummary)
	if trimmedAuthor != "" {
		b.Author = trimmedAuthor
	}
	if b.Version <= 0 {
		b.Version = 1
	}
	if trimmedSummary != "" {
		b.Version++
		entry := fmt.Sprintf("v%d (%s): %s", b.Version, time.Now().Format("2006-01-02"), trimmedSummary)
		b.ChangeLog = append(append([]string(nil), b.ChangeLog...), entry)
	}

	ordered := b.ExecutionOrder()
	sanitizedCards := make([]Card, 0, len(ordered))
	for _, c := range ordered {
		sanitizedCards = append(sanitizedCards, SanitizeCardForRecipe(c))
	}

	rec := PortingRecipe{
		Format:        RecipeFormat,
		SchemaVersion: CurrentSchemaVersion,
		LegacySchema:  CurrentSchemaVersion,
		Kind:          "board",
		Name:          b.Name,
		PortType:      b.PortType,
		Author:        b.Author,
		Version:       b.Version,
		ChangeSummary: trimmedSummary,
		ChangeLog:     append([]string(nil), b.ChangeLog...),
		DonorModel:    b.DonorModel,
		TargetModel:   b.TargetModel,
		ExportedAt:    time.Now().Format("2006-01-02 15:04:05"),
		Cards:         sanitizedCards,
	}
	return rec, b
}

// BuildSingleCardRecipe wraps one sanitized card into a shareable single-card recipe.
func BuildSingleCardRecipe(c Card, author string) PortingRecipe {
	sanitized := SanitizeCardForRecipe(c)
	return PortingRecipe{
		Format:        RecipeFormat,
		SchemaVersion: CurrentSchemaVersion,
		LegacySchema:  CurrentSchemaVersion,
		Kind:          "card",
		Name:          sanitized.Title,
		PortType:      PortBlank,
		Author:        strings.TrimSpace(author),
		Version:       1,
		ExportedAt:    time.Now().Format("2006-01-02 15:04:05"),
		SingleCard:    &sanitized,
	}
}

// NormalizeRecipe fills defaults for older or partial recipe payloads without failing.
func NormalizeRecipe(r *PortingRecipe) {
	if r == nil {
		return
	}
	if r.Format == "" {
		r.Format = RecipeFormat
	}
	if r.SchemaVersion <= 0 {
		if r.LegacySchema > 0 {
			r.SchemaVersion = r.LegacySchema
		} else {
			r.SchemaVersion = CurrentSchemaVersion
		}
	}
	r.LegacySchema = r.SchemaVersion
	if r.Kind != "card" && r.Kind != "board" {
		if r.SingleCard != nil && len(r.Cards) == 0 {
			r.Kind = "card"
		} else {
			r.Kind = "board"
		}
	}
	if !IsValidPortType(r.PortType) {
		r.PortType = PortBlank
	}
	if r.Version <= 0 {
		r.Version = 1
	}
	if strings.TrimSpace(r.Name) == "" {
		if r.SingleCard != nil && strings.TrimSpace(r.SingleCard.Title) != "" {
			r.Name = r.SingleCard.Title
		} else {
			r.Name = "导入的移植配方"
		}
	}
	if r.Kind == "card" && r.SingleCard != nil {
		b := Board{Cards: []Card{*r.SingleCard}}
		NormalizeBoard(&b)
		card := SanitizeCardForRecipe(b.Cards[0])
		r.SingleCard = &card
	} else {
		b := Board{Cards: r.Cards}
		NormalizeBoard(&b)
		cleaned := make([]Card, 0, len(b.Cards))
		for _, c := range b.Cards {
			cleaned = append(cleaned, SanitizeCardForRecipe(c))
		}
		r.Cards = cleaned
	}
}

// EncodeShareText compresses and base64url-encodes a recipe into a single copyable string
// (`OMNIFORGE-PORT-V1:...`) suitable for chat, CoolApk posts, or QR codes.
func EncodeShareText(r PortingRecipe) (string, error) {
	NormalizeRecipe(&r)
	raw, err := json.Marshal(r)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeConfigParseFailed, "序列化配方失败。", r.Name, err)
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInternalError, "创建配方压缩流失败。", "", err)
	}
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return "", apperr.Wrap(apperr.CodeInternalError, "压缩配方失败。", "", err)
	}
	if err := gz.Close(); err != nil {
		return "", apperr.Wrap(apperr.CodeInternalError, "关闭配方压缩流失败。", "", err)
	}
	return ShareTextPrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// DecodeRecipeInput parses a shared recipe from:
// 1. Compact share text (`OMNIFORGE-PORT-V1:...`, even when embedded inside surrounding post text)
// 2. URI link (`omniforge://port?data=...`)
// 3. Raw recipe JSON or legacy Board JSON (missing fields are filled with defaults)
func DecodeRecipeInput(input string) (PortingRecipe, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(input, "\uFEFF"))
	if trimmed == "" {
		return PortingRecipe{}, apperr.New(apperr.CodeConfigParseFailed, "配方内容为空，请粘贴配方文本或选择配方 JSON 文件。", "")
	}

	// 1. Extract embedded OMNIFORGE-PORT-V1: token if present anywhere in text.
	if idx := strings.Index(trimmed, ShareTextPrefix); idx >= 0 {
		rest := trimmed[idx+len(ShareTextPrefix):]
		token := rest
		for i, ch := range rest {
			if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '=' || ch == '+' || ch == '/') {
				token = rest[:i]
				break
			}
		}
		return decodeCompressedToken(token)
	}

	// 2. Extract omniforge://port?data=... URI if present.
	if idx := strings.Index(trimmed, ShareURIPrefix); idx >= 0 {
		rest := trimmed[idx:]
		if sp := strings.IndexAny(rest, " \t\r\n"); sp > 0 {
			rest = rest[:sp]
		}
		u, err := url.Parse(rest)
		if err == nil {
			if data := strings.TrimSpace(u.Query().Get("data")); data != "" {
				return decodeCompressedToken(strings.TrimPrefix(data, ShareTextPrefix))
			}
		}
	}

	// 3. Raw JSON object (recipe JSON, legacy snake_case schema, or raw Board JSON).
	return decodeRecipeJSON([]byte(trimmed))
}

func decodeCompressedToken(token string) (PortingRecipe, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return PortingRecipe{}, apperr.New(apperr.CodeConfigParseFailed, "分享码内容不完整。", "")
	}
	var compressed []byte
	var err error
	compressed, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		compressed, err = base64.StdEncoding.DecodeString(token)
		if err != nil {
			return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "无法解码分享码（Base64 格式无效）。", "", err)
		}
	}
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "分享码压缩数据损坏。", "", err)
	}
	defer gz.Close()
	// Limit decompressed payload to 16 MB for safety.
	raw, err := io.ReadAll(io.LimitReader(gz, 16<<20))
	if err != nil {
		return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "解压分享码失败。", "", err)
	}
	return decodeRecipeJSON(raw)
}

func decodeRecipeJSON(raw []byte) (PortingRecipe, error) {
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "无法解析配方 JSON 格式，请检查内容是否完整。", "", err)
	}

	// Accept snake_case aliases for older/hand-edited recipes without erroring.
	if _, has := probe["schemaVersion"]; !has {
		if sv, ok := probe["schema_version"]; ok {
			probe["schemaVersion"] = sv
		}
	}
	if _, has := probe["portType"]; !has {
		if pt, ok := probe["port_type"]; ok {
			probe["portType"] = pt
		}
	}
	if _, has := probe["donorModel"]; !has {
		if dm, ok := probe["donor_model"]; ok {
			probe["donorModel"] = dm
		}
	}
	if _, has := probe["targetModel"]; !has {
		if tm, ok := probe["target_model"]; ok {
			probe["targetModel"] = tm
		}
	}
	if _, has := probe["singleCard"]; !has {
		if sc, ok := probe["single_card"]; ok {
			probe["singleCard"] = sc
		}
	}

	normalizedRaw, err := json.Marshal(probe)
	if err != nil {
		return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "规范化配方 JSON 失败。", "", err)
	}

	var rec PortingRecipe
	if err := json.Unmarshal(normalizedRaw, &rec); err != nil {
		return PortingRecipe{}, apperr.Wrap(apperr.CodeConfigParseFailed, "配方数据结构无效。", "", err)
	}

	// Detect completely unrelated JSON object (neither recipe format nor cards/singleCard).
	_, hasCards := probe["cards"]
	_, hasSingle := probe["singleCard"]
	_, hasFormat := probe["format"]
	if !hasCards && !hasSingle && !hasFormat {
		return PortingRecipe{}, apperr.New(apperr.CodeConfigParseFailed, "JSON 内容不是有效的 OmniForge 移植配方（缺少 cards 或 singleCard 字段）。", "")
	}

	NormalizeRecipe(&rec)
	return rec, nil
}

// PreviewRecipeImport computes a human-readable diff between current (may be nil) and incoming recipe,
// plus the list of path fields that must be re-selected locally after import.
func PreviewRecipeImport(current *Board, incoming PortingRecipe) RecipeDiffPreview {
	NormalizeRecipe(&incoming)
	preview := RecipeDiffPreview{
		Kind:            incoming.Kind,
		SchemaVersion:   incoming.SchemaVersion,
		RecipeName:      incoming.Name,
		PortType:        incoming.PortType,
		Author:          incoming.Author,
		Version:         incoming.Version,
		ChangeSummary:   incoming.ChangeSummary,
		ChangeLog:       append([]string(nil), incoming.ChangeLog...),
		DonorModel:      incoming.DonorModel,
		TargetModel:     incoming.TargetModel,
		AddedCards:      []string{},
		RemovedCards:    []string{},
		ModifiedCards:   []string{},
		PathsToReselect: []string{},
		ScriptWarnings:  []RecipeScriptWarning{},
		Warnings:        []string{},
	}

	incomingCards := incoming.Cards
	if incoming.Kind == "card" && incoming.SingleCard != nil {
		incomingCards = []Card{*incoming.SingleCard}
	}
	preview.CardCount = len(incomingCards)

	for _, c := range incomingCards {
		if c.Type == CardModifyScript {
			cmd := strings.TrimSpace(stringFromMap(c.Config, "command"))
			preview.ScriptWarnings = append(preview.ScriptWarnings, RecipeScriptWarning{
				CardTitle: c.Title,
				Column:    string(c.Column),
				Enabled:   c.Enabled,
				Command:   cmd,
			})
			cmdDisplay := cmd
			if cmdDisplay == "" {
				cmdDisplay = "(空命令)"
			}
			if c.Enabled {
				preview.Warnings = append(preview.Warnings, fmt.Sprintf("安全警告：配方包含已启用的自定义脚本卡片「%s」，请逐字审阅命令内容后再决定是否导入/执行：%s", c.Title, cmdDisplay))
			} else {
				preview.Warnings = append(preview.Warnings, fmt.Sprintf("提示：配方包含已禁用的自定义脚本卡片「%s」（命令：%s），启用前请逐字审阅。", c.Title, cmdDisplay))
			}
		}
		switch c.Type {
		case CardInputDonor:
			preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新选择本地供体固件包", c.Title))
		case CardInputBase:
			preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新选择本地目标底包", c.Title))
		case CardInputGSI:
			preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新选择本地 GSI 镜像", c.Title))
		case CardInputProject:
			preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新绑定已有工程目录", c.Title))
		case CardInputExternal:
			extCount := 0
			if list, ok := c.Config["files"].([]any); ok {
				extCount += len(list)
			}
			if list, ok := c.Config["externalFiles"].([]any); ok {
				extCount += len(list)
			}
			if extCount > 0 {
				preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新选择 %d 个外部文件", c.Title, extCount))
			}
		case CardModifyRoot:
			preview.PathsToReselect = append(preview.PathsToReselect, fmt.Sprintf("%s：导入后需重新指定 boot 镜像与 Root 载荷", c.Title))
		}
	}

	if incoming.SchemaVersion > CurrentSchemaVersion {
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("该配方由较新版本（schema v%d）导出，未知字段将安全保留或使用默认配置。", incoming.SchemaVersion))
	}

	if current == nil || incoming.Kind == "card" {
		for _, c := range incomingCards {
			preview.AddedCards = append(preview.AddedCards, fmt.Sprintf("[%s] %s", c.Column, c.Title))
		}
		return preview
	}

	curOrdered := current.ExecutionOrder()
	curByKey := make(map[string]Card, len(curOrdered))
	curSeq := make([]string, 0, len(curOrdered))
	for _, c := range curOrdered {
		key := fmt.Sprintf("%s:%s", c.Type, c.Title)
		curByKey[key] = c
		curSeq = append(curSeq, key)
	}

	incByKey := make(map[string]Card, len(incomingCards))
	incSeq := make([]string, 0, len(incomingCards))
	for _, c := range incomingCards {
		key := fmt.Sprintf("%s:%s", c.Type, c.Title)
		incByKey[key] = c
		incSeq = append(incSeq, key)
		prev, existed := curByKey[key]
		if !existed {
			preview.AddedCards = append(preview.AddedCards, fmt.Sprintf("[%s] %s", c.Column, c.Title))
		} else {
			prevSan := SanitizeCardForRecipe(prev)
			pJSON, _ := json.Marshal(prevSan.Config)
			nJSON, _ := json.Marshal(c.Config)
			if prevSan.Column != c.Column || prevSan.Enabled != c.Enabled || prevSan.Note != c.Note || string(pJSON) != string(nJSON) {
				preview.ModifiedCards = append(preview.ModifiedCards, fmt.Sprintf("[%s] %s", c.Column, c.Title))
			}
		}
	}
	for _, c := range curOrdered {
		key := fmt.Sprintf("%s:%s", c.Type, c.Title)
		if _, ok := incByKey[key]; !ok {
			preview.RemovedCards = append(preview.RemovedCards, fmt.Sprintf("[%s] %s", c.Column, c.Title))
		}
	}
	if len(curSeq) == len(incSeq) {
		for i := range curSeq {
			if curSeq[i] != incSeq[i] {
				preview.OrderChanged = true
				break
			}
		}
	} else {
		preview.OrderChanged = true
	}

	return preview
}

// MaterializeRecipeAsBoard forks a portable recipe into a brand-new local Board instance.
func MaterializeRecipeAsBoard(r PortingRecipe) Board {
	NormalizeRecipe(&r)
	now := time.Now().Format("2006-01-02 15:04:05")
	cards := make([]Card, 0, len(r.Cards))
	srcCards := r.Cards
	if r.Kind == "card" && r.SingleCard != nil {
		srcCards = []Card{*r.SingleCard}
	}
	for _, c := range srcCards {
		cloned := SanitizeCardForRecipe(c)
		cloned.ID = NewID("card")
		cards = append(cards, cloned)
	}
	b := Board{
		SchemaVersion: CurrentSchemaVersion,
		ID:            NewID("board"),
		Name:          r.Name,
		PortType:      r.PortType,
		Author:        r.Author,
		Version:       max(1, r.Version),
		ChangeLog:     append([]string(nil), r.ChangeLog...),
		DonorModel:    r.DonorModel,
		TargetModel:   r.TargetModel,
		CreatedAt:     now,
		UpdatedAt:     now,
		Cards:         cards,
	}
	NormalizeBoard(&b)
	return b
}

// MaterializeSingleCard extracts a single card from a recipe (either kind="card" or a 1-card board recipe)
// ready to be inserted into an existing board.
func MaterializeSingleCard(r PortingRecipe, targetCol ColumnID) (Card, error) {
	NormalizeRecipe(&r)
	var src *Card
	if r.SingleCard != nil {
		src = r.SingleCard
	} else if len(r.Cards) > 0 {
		src = &r.Cards[0]
	}
	if src == nil {
		return Card{}, apperr.New(apperr.CodeConfigParseFailed, "配方中不包含可导入的卡片。", "")
	}
	card := SanitizeCardForRecipe(*src)
	card.ID = NewID("card")
	if IsValidColumn(targetCol) {
		card.Column = targetCol
	}
	return card, nil
}
