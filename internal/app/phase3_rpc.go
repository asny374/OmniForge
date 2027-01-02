package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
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
	var walk func(list []scheme.PipelineStep)
	walk = func(list []scheme.PipelineStep) {
		for _, st := range list {
			stepCounter++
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
				sum := sha256.Sum256([]byte(cmdPath + "\x00" + strings.Join(args, "\x00") + "\x00" + workDir))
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
				walk(st.Steps)
			}
		}
	}
	walk(steps)
	return out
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
		if strings.TrimSpace(doc.Meta.Source) != "" {
			source = strings.TrimSpace(doc.Meta.Source)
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
		if entry.Source != "" {
			source = entry.Source
		} else if entry.Builtin {
			source = "builtin"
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

// ResumeTaskWithCommandConfirmation persists freshly approved run_command hashes onto a scheme
// checkpoint and resumes it cleanly (REQ-08 legacy checkpoint recovery).
func (s *Service) ResumeTaskWithCommandConfirmation(cpID string, approvedCommandHashes []string) Response[string] {
	if s.checkpoints == nil {
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeInternalError, "检查点存储未初始化。", ""))
	}
	cp, err := s.checkpoints.Get(cpID)
	if err != nil {
		return errResp[string](s.logger, "checkpoint", err)
	}
	if cp.Params == nil {
		cp.Params = map[string]any{}
	}
	cp.Params["confirmRunCommand"] = true
	cp.Params["approvedCommandHashes"] = approvedCommandHashes
	if err := s.checkpoints.Save(cp); err != nil {
		return errResp[string](s.logger, "checkpoint", err)
	}
	return s.ResumeTaskCheckpoint(cpID)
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

// ApplyPortingVintfPatch writes selected VINTF alignments with a porting snapshot (REQ-05).
func (s *Service) ApplyPortingVintfPatch(boardID, cardID, donorRoot, baseRoot string, selections []porting.VintfAlignSelection) Response[porting.VintfAlignPatchPlan] {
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
	if strings.TrimSpace(boardID) != "" && s.portingStore != nil {
		if b, err := s.portingStore.Get(boardID); err == nil {
			board = b
		}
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
