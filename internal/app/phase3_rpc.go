package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/knowledge"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/scheme"
)

// SchemeRunCommandItem describes one structured run_command entry for confirmation UI (REQ-08).
type SchemeRunCommandItem struct {
	StepIndex       int      `json:"stepIndex"`
	Cmd             string   `json:"cmd"`
	Args            []string `json:"args"`
	ExpandedExample string   `json:"expandedExample"`
	VarsUsed        []string `json:"varsUsed"`
	WorkDir         string   `json:"workDir,omitempty"`
	Hash            string   `json:"hash"`
	Source          string   `json:"source"` // builtin | user | imported
}

// SchemeRunCommandsInspection returns structured run_command items + scheme provenance hash (REQ-08).
type SchemeRunCommandsInspection struct {
	SchemeID   string                 `json:"schemeId,omitempty"`
	SchemeHash string                 `json:"schemeHash"`
	Source     string                 `json:"source"` // builtin | user | imported
	SourceHash string                 `json:"sourceHash,omitempty"`
	Commands   []SchemeRunCommandItem `json:"commands"`
}

var schemeTemplateVarRe = regexp.MustCompile(`\$\{([a-zA-Z0-9_]+)\}`)

func expandExampleTemplate(s string) (string, []string) {
	seen := map[string]bool{}
	var vars []string
	out := schemeTemplateVarRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := schemeTemplateVarRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		name := sub[1]
		if !seen[name] {
			seen[name] = true
			vars = append(vars, name)
		}
		switch name {
		case "partition":
			return "system"
		case "model":
			return "houji"
		case "version":
			return "OS2.0.1"
		case "package_path":
			return "<package_path>"
		case "output_dir":
			return "<output_dir>"
		default:
			return "<" + name + ">"
		}
	})
	sort.Strings(vars)
	return out, vars
}

func collectStructuredRunCommands(steps []scheme.PipelineStep, source string) []SchemeRunCommandItem {
	var out []SchemeRunCommandItem
	stepCounter := 0
	var walk func(list []scheme.PipelineStep, scopeCtx string)
	walk = func(list []scheme.PipelineStep, scopeCtx string) {
		for _, st := range list {
			stepCounter++
			whenStr := ""
			if st.When != nil {
				if rawW, err := json.Marshal(st.When); err == nil {
					whenStr = string(rawW)
				}
			}
			filterStr := ""
			if len(st.Filter) > 0 {
				filterStr = strings.Join(st.Filter, ",")
			}
			stepScope := scopeCtx + "|w=" + whenStr + "|f=" + filterStr
			if strings.TrimSpace(st.Step) == "run_command" {
				cmdPath := ""
				workDir := ""
				var args []string
				if st.Params != nil {
					if rawCmd, ok := st.Params["cmd"]; ok && rawCmd != nil {
						cmdPath = strings.TrimSpace(fmt.Sprint(rawCmd))
					}
					if rawArgs, ok := st.Params["args"]; ok && rawArgs != nil {
						args = toStringSlice(rawArgs, nil)
					}
					if rawWD, ok := st.Params["workdir"]; ok && rawWD != nil {
						workDir = strings.TrimSpace(fmt.Sprint(rawWD))
					}
				}
				fullRaw := strings.TrimSpace(cmdPath + " " + strings.Join(args, " "))
				expanded, varsUsed := expandExampleTemplate(fullRaw)
				if workDir != "" {
					_, wdVars := expandExampleTemplate(workDir)
					for _, v := range wdVars {
						found := false
						for _, existing := range varsUsed {
							if existing == v {
								found = true
								break
							}
						}
						if !found {
							varsUsed = append(varsUsed, v)
						}
					}
					sort.Strings(varsUsed)
				}
				// Include command, args, workdir, and execution scope (when/filter) in hash so editing
				// branch conditions or partition filters invalidates prior command approval (REQ-08).
				sum := sha256.Sum256([]byte(cmdPath + "\x00" + strings.Join(args, "\x00") + "\x00" + workDir + "\x00" + stepScope))
				if varsUsed == nil {
					varsUsed = []string{}
				}
				if args == nil {
					args = []string{}
				}
				out = append(out, SchemeRunCommandItem{
					StepIndex:       stepCounter,
					Cmd:             cmdPath,
					Args:            args,
					ExpandedExample: expanded,
					VarsUsed:        varsUsed,
					WorkDir:         workDir,
					Hash:            hex.EncodeToString(sum[:])[:16],
					Source:          source,
				})
			}
			if len(st.Steps) > 0 {
				walk(st.Steps, stepScope)
			}
		}
	}
	walk(steps, "")
	return out
}

// verifyApprovedCommandHashes checks that approvedHashes covers every run_command item in cmds.
func verifyApprovedCommandHashes(cmds []SchemeRunCommandItem, approvedHashes []string) error {
	if len(cmds) == 0 {
		return nil
	}
	approvedSet := make(map[string]bool, len(approvedHashes))
	for _, h := range approvedHashes {
		if t := strings.TrimSpace(h); t != "" {
			approvedSet[t] = true
		}
	}
	var missing []string
	for _, c := range cmds {
		if !approvedSet[c.Hash] {
			missing = append(missing, c.ExpandedExample)
		}
	}
	if len(missing) > 0 {
		return apperr.New(
			apperr.CodeBlocked,
			fmt.Sprintf("方案包含 %d 条尚未逐条哈希确认的外部命令（run_command）：%s。请先预览完整命令并在确认后执行。", len(missing), strings.Join(missing, " ; ")),
			"",
		)
	}
	return nil
}

// InspectSchemeRunCommandsDetailed returns structured run_command items with expanded examples,
// referenced variables, workdir, provenance source, and deterministic command hashes (REQ-08).
func (s *Service) InspectSchemeRunCommandsDetailed(schemeID, rawYAML string) Response[SchemeRunCommandsInspection] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	var doc scheme.Document
	source := "user"
	sourceHash := ""
	yamlBody := strings.TrimSpace(rawYAML)

	if yamlBody != "" {
		parsed, err := scheme.ParseYAML([]byte(yamlBody))
		if err != nil {
			return errResp[SchemeRunCommandsInspection](s.logger, "scheme", err)
		}
		doc = parsed
		// Never let untrusted inline YAML spoof meta.source="builtin"!
		if strings.EqualFold(strings.TrimSpace(doc.Meta.Source), "imported") {
			source = "imported"
		} else {
			source = "user"
		}
		sourceHash = strings.TrimSpace(doc.Meta.SourceHash)
	} else if strings.TrimSpace(schemeID) != "" {
		if s.schemeStore == nil {
			return errResp[SchemeRunCommandsInspection](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "方案仓库未初始化。", ""))
		}
		entry, err := s.schemeStore.Get(schemeID)
		if err != nil {
			return errResp[SchemeRunCommandsInspection](s.logger, "scheme", err)
		}
		doc = entry.Document
		yamlBody = entry.RawYAML
		if entry.Builtin {
			source = "builtin"
		} else if strings.EqualFold(strings.TrimSpace(entry.Source), "imported") {
			source = "imported"
		} else {
			source = "user"
		}
		sourceHash = entry.SourceHash
	} else {
		return okResp(SchemeRunCommandsInspection{Source: "user", Commands: []SchemeRunCommandItem{}})
	}

	h := sha256.Sum256([]byte(yamlBody))
	schemeHash := hex.EncodeToString(h[:])[:16]
	if sourceHash == "" {
		sourceHash = hex.EncodeToString(h[:])
	}
	cmds := collectStructuredRunCommands(doc.Pipeline, source)
	if cmds == nil {
		cmds = []SchemeRunCommandItem{}
	}
	return okResp(SchemeRunCommandsInspection{
		SchemeID:   schemeID,
		SchemeHash: schemeHash,
		Source:     source,
		SourceHash: sourceHash,
		Commands:   cmds,
	})
}

// ResumeTaskWithCommandConfirmation validates freshly approved run_command hashes against the
// checkpoint's scheme under exclusive checkpoint ownership and resumes it atomically (REQ-08).
func (s *Service) ResumeTaskWithCommandConfirmation(cpID string, approvedCommandHashes []string) Response[string] {
	if s.checkpoints == nil {
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeInternalError, "检查点存储未初始化。", ""))
	}
	cleanID := strings.TrimSpace(cpID)
	tok, claimed := s.claimCheckpoint(cleanID)
	if !claimed {
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeStateSaveFailed, "该任务正在运行中，请勿重复启动。", cleanID))
	}
	cp, err := s.checkpoints.Get(cleanID)
	if err != nil {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", err)
	}
	if cp.Kind != checkpoint.KindSchemeRun {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeUnsupportedFormat, "仅方案管线检查点支持命令确认续做。", cp.Kind))
	}
	if cp.Status == checkpoint.StatusCompleted {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeInvalidPath, "该任务检查点已完成，无需续做。", cleanID))
	}
	if cp.Status == checkpoint.StatusInProgress {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeStateSaveFailed, "该任务正在运行中，请勿重复启动。", cleanID))
	}

	rawYAML, _ := cp.Params["rawYaml"].(string)
	schemeID, _ := cp.Params["schemeId"].(string)
	insp := s.InspectSchemeRunCommandsDetailed(schemeID, rawYAML)
	if !insp.OK {
		s.releaseCheckpoint(cleanID, tok)
		if insp.Error != nil {
			return Response[string]{OK: false, Error: insp.Error}
		}
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeConfigParseFailed, "无法解析断点对应的方案命令，已拒绝续做。", cleanID))
	}
	if vErr := verifyApprovedCommandHashes(insp.Data.Commands, approvedCommandHashes); vErr != nil {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", vErr)
	}

	if cp.Params == nil {
		cp.Params = map[string]any{}
	}
	hashesAny := make([]any, 0, len(approvedCommandHashes))
	for _, h := range approvedCommandHashes {
		if t := strings.TrimSpace(h); t != "" {
			hashesAny = append(hashesAny, t)
		}
	}
	cp.Params["confirmRunCommand"] = true
	cp.Params["approvedCommandHashes"] = hashesAny
	if err := s.checkpoints.Save(cp); err != nil {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", err)
	}
	return s.resumeSchemeCheckpoint(cp, tok)
}

// AlignPortingVintf scans donor & base VINTF manifest/matrix XML files by (interface, instance, version, format) (REQ-05).
func (s *Service) AlignPortingVintf(donorRoot, baseRoot, fileFilter, ifaceFilter string) Response[porting.VintfAlignReport] {
	return okResp(porting.AlignVintfDiff(donorRoot, baseRoot, fileFilter, ifaceFilter))
}

// PreviewPortingVintfPatch generates minimal XML unified diffs for selected VINTF alignments (REQ-05).
func (s *Service) PreviewPortingVintfPatch(donorRoot, baseRoot string, selections []porting.VintfAlignSelection) Response[porting.VintfAlignPatchPlan] {
	plan, err := porting.BuildVintfAlignmentPatchPlan(donorRoot, baseRoot, selections)
	if err != nil {
		return errResp[porting.VintfAlignPatchPlan](s.logger, "porting", err)
	}
	return okResp(plan)
}

// ApplyPortingVintfPatch writes selected VINTF alignments with workspace/project locks and a porting snapshot (REQ-05).
func (s *Service) ApplyPortingVintfPatch(boardID, cardID, donorRoot, baseRoot string, selections []porting.VintfAlignSelection) Response[porting.VintfAlignPatchPlan] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if bid := strings.TrimSpace(boardID); bid != "" {
		s.portingRunMu.Lock()
		_, running := s.portingActiveBoards[bid]
		s.portingRunMu.Unlock()
		if running {
			return errResp[porting.VintfAlignPatchPlan](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请等待完成或停止后再写入 VINTF 对齐补丁。", bid))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	unlock, lErr := s.lockProjectContext(ctx, baseRoot)
	if lErr != nil {
		return errResp[porting.VintfAlignPatchPlan](s.logger, "porting", lErr)
	}
	defer unlock()

	plan, err := porting.ApplyVintfAlignmentPatch(donorRoot, baseRoot, selections, s.portingSnaps, boardID, cardID)
	if err != nil {
		return errResp[porting.VintfAlignPatchPlan](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("VINTF HAL 对齐已写入 %d 个文件（快照 %s）", len(plan.Files), plan.SnapshotID), baseRoot)
	return okResp(plan)
}

// SearchKnowledgeBase searches the read-only symptom-to-fix porting knowledge index (REQ-06).
func (s *Service) SearchKnowledgeBase(query string) Response[knowledge.SearchResult] {
	return okResp(knowledge.Search(query))
}

// AutofillStructuredReleaseNotes derives structured release note fields from a board and optional output dir (REQ-09).
func (s *Service) AutofillStructuredReleaseNotes(boardID, outputDir string) Response[porting.StructuredReleaseNotes] {
	var board porting.Board
	if strings.TrimSpace(boardID) != "" {
		s.workspaceMu.RLock()
		if s.portingStore != nil {
			if b, err := s.portingStore.Get(boardID); err == nil {
				board = b
			}
		}
		s.workspaceMu.RUnlock()
	}
	var compatPtr *porting.CompatPreflightReport
	if strings.TrimSpace(boardID) != "" {
		if cr := s.RunBoardCompatPreflight(boardID); cr.OK {
			rep := cr.Data
			compatPtr = &rep
		}
	}
	return okResp(porting.AutofillStructuredReleaseNotes(board, compatPtr, outputDir))
}

// ExportStructuredReleaseNotes produces Markdown + JSON + non-blocking pre-export audit (REQ-09).
func (s *Service) ExportStructuredReleaseNotes(notes porting.StructuredReleaseNotes) Response[porting.ReleaseNotesExportBundle] {
	return okResp(porting.ExportStructuredReleaseNotes(notes))
}
