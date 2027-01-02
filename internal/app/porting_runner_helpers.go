package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/taskqueue"
)

func resolveBoardRoots(b *porting.Board) (donorRoot, baseRoot string) {
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		u := firstNonEmptyStr(cfgStr(c.Config, "unpackedRoot"), cfgStr(c.Config, "sourcePath"))
		if u == "" {
			continue
		}
		if st, err := os.Stat(u); err != nil || !st.IsDir() {
			continue
		}
		switch c.Type {
		case porting.CardInputDonor, porting.CardInputGSI:
			if donorRoot == "" {
				donorRoot = u
			}
		case porting.CardInputBase:
			if baseRoot == "" {
				baseRoot = u
			}
		case porting.CardInputProject:
			if cfgStr(c.Config, "role") == "base" {
				if baseRoot == "" {
					baseRoot = u
				}
			} else if donorRoot == "" {
				donorRoot = u
			}
		}
	}
	return donorRoot, baseRoot
}

func inspectBoardSide(ctx context.Context, b *porting.Board, role string) *porting.InputInspection {
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		matches := (role == "donor" && c.Type == porting.CardInputDonor) ||
			(role == "base" && c.Type == porting.CardInputBase) ||
			(role == "gsi" && c.Type == porting.CardInputGSI)
		if !matches {
			continue
		}
		src := strings.TrimSpace(cfgStr(c.Config, "sourcePath"))
		if src == "" {
			continue
		}
		if insp, err := porting.InspectInputSource(ctx, src, role); err == nil {
			return &insp
		}
	}
	return nil
}

func normalizePartToken(fileName string) string {
	n := strings.ToLower(strings.TrimSpace(fileName))
	n = strings.TrimSuffix(n, ".img")
	n = strings.TrimSuffix(n, ".raw")
	n = strings.TrimSuffix(n, "_a")
	n = strings.TrimSuffix(n, "_b")
	return n
}

func copyFilePorting(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return clErr
}

func findBoardPartitionImage(board *porting.Board, targetPart, preferRole string) string {
	targetNorm := normalizePartToken(targetPart)
	var fallback string
	for _, c := range board.Cards {
		if !c.Enabled || !strings.HasPrefix(string(c.Type), "input_") {
			continue
		}
		isPreferred := (preferRole == "base" && c.Type == porting.CardInputBase) ||
			(preferRole == "donor" && (c.Type == porting.CardInputDonor || c.Type == porting.CardInputGSI))
		if src := strings.TrimSpace(cfgStr(c.Config, "sourcePath")); src != "" {
			if st, err := os.Stat(src); err == nil && !st.IsDir() && normalizePartToken(filepath.Base(src)) == targetNorm {
				if isPreferred {
					return src
				}
				if fallback == "" {
					fallback = src
				}
			}
		}
		var insp porting.InputInspection
		if err := decodeConfigField(c.Config["inspection"], &insp); err == nil {
			for _, p := range insp.Partitions {
				if p.ImagePath != "" && normalizePartToken(p.Name) == targetNorm {
					if st, err := os.Stat(p.ImagePath); err == nil && !st.IsDir() {
						if isPreferred {
							return p.ImagePath
						}
						if fallback == "" {
							fallback = p.ImagePath
						}
					}
				}
			}
		}
	}
	return fallback
}

func collectExportImagePaths(board *porting.Board, card *porting.Card) []string {
	// 1. Explicit per-card image list always takes priority if configured.
	if card != nil {
		var explicit []string
		seenPart := make(map[string]bool)
		if rawList, ok := card.Config["imagePaths"].([]any); ok {
			for _, v := range rawList {
				if p := strings.TrimSpace(fmt.Sprint(v)); p != "" {
					if st, err := os.Stat(p); err == nil && !st.IsDir() {
						pn := normalizePartToken(filepath.Base(p))
						if pn != "" && seenPart[pn] {
							continue
						}
						if pn != "" {
							seenPart[pn] = true
						}
						explicit = append(explicit, p)
					}
				}
			}
		}
		if len(explicit) > 0 {
			return explicit
		}
	}

	// 2. Collect upstream produced images from Modify/Output cards (super / vbmeta / patched boot) first.
	byPart := make(map[string]string)
	var order []string
	putImg := func(part, imgPath string, overwrite bool) {
		if part == "" || imgPath == "" {
			return
		}
		st, err := os.Stat(imgPath)
		if err != nil || st.IsDir() {
			return
		}
		if _, exists := byPart[part]; !exists {
			order = append(order, part)
			byPart[part] = imgPath
		} else if overwrite {
			byPart[part] = imgPath
		}
	}

	for _, c := range board.Cards {
		if !c.Enabled || c.LastRun == nil {
			continue
		}
		if c.Type == porting.CardOutputSuper || c.Type == porting.CardOutputAVB || c.Type == porting.CardModifyRoot {
			for _, outP := range c.LastRun.OutputPaths {
				if strings.HasSuffix(strings.ToLower(outP), ".img") {
					putImg(normalizePartToken(filepath.Base(outP)), outP, true)
				}
			}
		}
	}

	// 3. Build donor and base image maps from enabled input cards.
	donorImgs := make(map[string]string)
	baseImgs := make(map[string]string)
	var inputOrder []string
	recordInput := func(target map[string]string, part, imgPath string) {
		if part == "" || imgPath == "" {
			return
		}
		if st, err := os.Stat(imgPath); err != nil || st.IsDir() {
			return
		}
		if _, ok := target[part]; !ok {
			target[part] = imgPath
			inputOrder = append(inputOrder, part)
		}
	}

	for _, c := range board.Cards {
		if !c.Enabled || !strings.HasPrefix(string(c.Type), "input_") {
			continue
		}
		isBase := c.Type == porting.CardInputBase || (c.Type == porting.CardInputProject && cfgStr(c.Config, "role") == "base")
		destMap := donorImgs
		if isBase {
			destMap = baseImgs
		}
		var insp porting.InputInspection
		if err := decodeConfigField(c.Config["inspection"], &insp); err == nil {
			for _, p := range insp.Partitions {
				recordInput(destMap, normalizePartToken(p.Name), p.ImagePath)
			}
		}
	}

	// 4. Respect decision_partitions choices (donor / base / merge / drop) if present!
	var decisionRows []porting.PartitionDecisionRow
	for _, c := range board.Cards {
		if c.Enabled && c.Type == porting.CardDecisionPartitions {
			_ = decodeConfigField(c.Config["rows"], &decisionRows)
			if len(decisionRows) > 0 {
				break
			}
		}
	}

	if len(decisionRows) > 0 {
		for _, r := range decisionRows {
			pn := normalizePartToken(r.Name)
			switch r.Action {
			case "drop":
				continue
			case "donor":
				if p := donorImgs[pn]; p != "" {
					putImg(pn, p, false)
				} else if p := baseImgs[pn]; p != "" {
					putImg(pn, p, false)
				}
			default: // "base" | "merge"
				if p := baseImgs[pn]; p != "" {
					putImg(pn, p, false)
				} else if p := donorImgs[pn]; p != "" {
					putImg(pn, p, false)
				}
			}
		}
	} else {
		// No partition decision card configured: deduplicate by partition name (prefer base for low-level, donor otherwise).
		for _, pn := range inputOrder {
			if p := baseImgs[pn]; p != "" {
				putImg(pn, p, false)
			} else if p := donorImgs[pn]; p != "" {
				putImg(pn, p, false)
			}
		}
	}

	hasSuper := byPart["super"] != ""
	isFastbootExport := card != nil && card.Type == porting.CardOutputExportFastboot
	superDynamicSet := make(map[string]bool)
	for _, r := range decisionRows {
		if r.InSuper {
			superDynamicSet[normalizePartToken(r.Name)] = true
		}
	}

	list := make([]string, 0, len(order))
	seenPaths := make(map[string]bool, len(order))
	for _, pn := range order {
		if isFastbootExport && hasSuper && pn != "super" && superDynamicSet[pn] {
			continue
		}
		if p := byPart[pn]; p != "" {
			id := pathIdentity(p)
			if seenPaths[id] {
				continue
			}
			seenPaths[id] = true
			list = append(list, p)
		}
	}
	return list
}

// collectBoardRepackWorkTrees discovers candidate unpacked partition worktrees that CardOutputSuper
// may repack so runPortingCardWithLock can acquire all project locks in one canonical sorted batch.
func collectBoardRepackWorkTrees(board *porting.Board, donorRoot, baseRoot string) []string {
	if board == nil {
		return nil
	}
	roots := []string{}
	if donorRoot != "" {
		roots = append(roots, donorRoot)
	}
	if baseRoot != "" && !strings.EqualFold(filepath.Clean(baseRoot), filepath.Clean(donorRoot)) {
		roots = append(roots, baseRoot)
	}
	seen := make(map[string]bool)
	var out []string
	for _, root := range roots {
		partRoots := []string{
			filepath.Join(root, wsDirPartitions),
			filepath.Join(root, "partitions"),
			root,
		}
		for _, pr := range partRoots {
			entries, err := os.ReadDir(pr)
			if err != nil {
				continue
			}
			for _, de := range entries {
				if !de.IsDir() {
					continue
				}
				candDir := filepath.Join(pr, de.Name())
				wtDir := filepath.Join(candDir, "work")
				ctxDir := filepath.Join(candDir, "context")
				if st, sErr := os.Stat(wtDir); sErr != nil || !st.IsDir() {
					continue
				}
				if _, bErr := fsctx.Load(ctxDir); bErr != nil {
					continue
				}
				k := projectLockKey(wtDir)
				if k != "" && !seen[k] {
					seen[k] = true
					out = append(out, wtDir)
				}
			}
		}
	}
	return out
}

// repackModifiedBoardWorkTrees finds unpacked OmniForge partition worktrees (with context/meta.json)
// that were modified by upstream porting cards (prop merge, file patch, fstab, selinux, debloat, etc.)
// and repacks them into fresh ext4/EROFS .img files so CardOutputSuper packs the modified trees.
// N12: If a worktree has files newer than the raw partition .img (edited outside the board) and was NOT
// touched by any board card, explicitly warn that the old .img was packed instead of staying silent.
func (s *Service) repackModifiedBoardWorkTrees(
	ctx context.Context,
	board *porting.Board,
	donorRoot, baseRoot string,
	erofsCompressor string,
	existingImgByPart map[string]string,
	rep taskqueue.Reporter,
	alreadyLocked map[string]bool,
) (map[string]string, []string, []string, error) {
	out := make(map[string]string)
	var comps []string
	var extWarnings []string
	if board == nil {
		return out, comps, extWarnings, nil
	}
	// Collect all file paths modified by upstream cards on this board.
	var touched []string
	for _, c := range board.Cards {
		if !c.Enabled || c.LastRun == nil {
			continue
		}
		for _, f := range c.LastRun.ChangedFiles {
			if strings.TrimSpace(f) != "" {
				touched = append(touched, filepath.Clean(f))
			}
		}
	}

	// Map partition name -> chosen side root based on decision_partitions (default donor for system/product, base otherwise).
	sideByPart := make(map[string]string)
	for _, c := range board.Cards {
		if c.Enabled && c.Type == porting.CardDecisionPartitions {
			var rows []porting.PartitionDecisionRow
			if decodeConfigField(c.Config["rows"], &rows) == nil {
				for _, r := range rows {
					pn := normalizePartToken(r.Name)
					if r.Action == "donor" && donorRoot != "" {
						sideByPart[pn] = donorRoot
					} else if (r.Action == "base" || r.Action == "merge") && baseRoot != "" {
						sideByPart[pn] = baseRoot
					}
				}
			}
		}
	}

	// Discover candidate partition projects under donorRoot and baseRoot whose WorkTree contains any touched file.
	roots := []string{}
	if donorRoot != "" {
		roots = append(roots, donorRoot)
	}
	if baseRoot != "" && !strings.EqualFold(filepath.Clean(baseRoot), filepath.Clean(donorRoot)) {
		roots = append(roots, baseRoot)
	}

	toolsDir := s.settingsMgr.Get().Paths.ToolsWorkDir
	seenWorkTree := make(map[string]bool)
	for _, root := range roots {
		partRoots := []string{
			filepath.Join(root, wsDirPartitions),
			filepath.Join(root, "partitions"),
			root,
		}
		for _, pr := range partRoots {
			entries, err := os.ReadDir(pr)
			if err != nil {
				continue
			}
			for _, de := range entries {
				if !de.IsDir() {
					continue
				}
				candDir := filepath.Join(pr, de.Name())
				wtDir := filepath.Join(candDir, "work")
				ctxDir := filepath.Join(candDir, "context")
				if st, sErr := os.Stat(wtDir); sErr != nil || !st.IsDir() {
					continue
				}
				bundle, bErr := fsctx.Load(ctxDir)
				if bErr != nil {
					continue
				}
				wtKey := pathIdentity(wtDir)
				if seenWorkTree[wtKey] {
					continue
				}
				seenWorkTree[wtKey] = true

				pn := normalizePartToken(bundle.Meta.PartitionName)
				if pn == "" {
					pn = normalizePartToken(de.Name())
				}
				if chosenRoot, ok := sideByPart[pn]; ok && !strings.EqualFold(filepath.Clean(chosenRoot), filepath.Clean(root)) {
					continue
				}
				// Check whether any touched file lies inside wtDir (or candDir).
				isTouched := false
				cleanWT := filepath.Clean(wtDir)
				for _, tf := range touched {
					if rel, rErr := filepath.Rel(cleanWT, tf); rErr == nil && rel != "." && filepath.IsLocal(rel) {
						isTouched = true
						break
					}
				}
				if !isTouched {
					// N12: Check if user edited files inside wtDir outside the board (newer than existing raw .img).
					if rawImg := existingImgByPart[pn]; rawImg != "" {
						if imgSt, iErr := os.Stat(rawImg); iErr == nil {
							if hasFileNewerThan(cleanWT, imgSt.ModTime()) {
								extWarnings = append(extWarnings, fmt.Sprintf("分区 %s 工作树存在看板外手动改动（晚于 %s），本次未自动回打包，Super 仍使用了旧镜像", pn, filepath.Base(rawImg)))
							}
						}
					}
					continue
				}

				proj := partitionProject{
					Dir:        candDir,
					WorkTree:   wtDir,
					ContextDir: ctxDir,
				}
				unlock := func() {}
				if !alreadyLocked[projectLockKey(wtDir)] {
					var lErr error
					unlock, lErr = s.lockProjectContext(ctx, wtDir)
					if lErr != nil {
						return nil, nil, nil, lErr
					}
				}
				switch strings.ToLower(bundle.Meta.FilesystemType) {
				case "erofs":
					exp, rErr := s.executeErofsRepackLocked(ctx, rep, proj, toolsDir, ErofsRepackOptions{
						WorkTree:         wtDir,
						OutputFileName:   pn + ".img",
						OutputSparseMode: "raw",
						Compressor:       erofsCompressor,
					})
					unlock()
					if rErr != nil {
						return nil, nil, nil, rErr
					}
					out[pn] = exp.Outcome.ImagePath
					if exp.Outcome.Compressor != "" {
						comps = append(comps, fmt.Sprintf("%s=%s", pn, exp.Outcome.Compressor))
					}
				case "ext4":
					exp, rErr := s.executeExt4RepackLocked(ctx, rep, proj, toolsDir, Ext4RepackOptions{
						WorkTree:         wtDir,
						OutputFileName:   pn + ".img",
						SizeMode:         "auto",
						OutputSparseMode: "raw",
					})
					unlock()
					if rErr != nil {
						return nil, nil, nil, rErr
					}
					out[pn] = exp.ImagePath
				default:
					unlock()
				}
			}
		}
	}
	return out, comps, extWarnings, nil
}

func hasFileNewerThan(dir string, cutoff time.Time) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil && info.ModTime().After(cutoff.Add(1500*time.Millisecond)) {
			found = true
		}
		return nil
	})
	return found
}

func cfgInt64(m map[string]any, key string, def int64) int64 {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return int64(t)
	case int64:
		return t
	case float64:
		return int64(t)
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil {
			return n
		}
	}
	return def
}

func decodeConfigField(raw any, out any) error {
	if raw == nil {
		return fmt.Errorf("nil")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func cfgStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func cfgBool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
