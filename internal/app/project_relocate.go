package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/settings"
)

// relocateMovedProjectRegistries updates internal project registries (partition project-state,
// project-outputs, and fastboot-projects) when the portable OmniForge_Data folder has been moved
// to a different drive or directory. External project paths outside OmniForge_Data are never modified.
func (s *Service) relocateMovedProjectRegistries() int {
	total := 0
	total += s.relocatePartitionProjectStates()
	total += s.relocateProjectOutputRecords()
	total += s.relocateFastbootProjectRecords()
	if total > 0 {
		ResetWorkspaceStorageCache()
	}
	return total
}

func (s *Service) relocatePartitionProjectStates() int {
	stateRoot := s.projectStateRoot()
	entries, err := os.ReadDir(stateRoot)
	if err != nil {
		return 0
	}
	relocated := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		oldStateDir := filepath.Join(stateRoot, entry.Name())
		recPath := filepath.Join(oldStateDir, partitionProjectFile)
		raw, err := os.ReadFile(recPath)
		if err != nil {
			continue
		}
		var rec partitionProjectRecord
		if json.Unmarshal(raw, &rec) != nil || rec.SchemaVersion != 1 || strings.TrimSpace(rec.WorkTree) == "" {
			continue
		}
		// Only relocate if the original path no longer exists on disk.
		if st, err := os.Stat(rec.WorkTree); err == nil && st.IsDir() {
			continue
		}
		newTreeRaw, ok := settings.RelocatePathInsideDataDir(rec.WorkTree, s.dataRoot)
		if !ok {
			continue
		}
		newTree, err := canonicalDir(newTreeRaw)
		if err != nil {
			continue
		}
		newStateDir := s.partitionStateDir(newTree)
		if pathIdentity(newStateDir) == pathIdentity(oldStateDir) {
			continue
		}
		if _, err := os.Stat(newStateDir); err == nil {
			continue // Target hash already exists; do not overwrite.
		}
		if err := os.Rename(oldStateDir, newStateDir); err != nil {
			continue
		}
		rec.WorkTree = newTree
		data, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			continue
		}
		tmp := filepath.Join(newStateDir, ".project-relocate.tmp")
		if err := os.WriteFile(tmp, data, 0o644); err == nil {
			if err := os.Rename(tmp, filepath.Join(newStateDir, partitionProjectFile)); err != nil {
				_ = os.Remove(filepath.Join(newStateDir, partitionProjectFile))
				_ = os.Rename(tmp, filepath.Join(newStateDir, partitionProjectFile))
			}
		}
		relocated++
	}
	return relocated
}

func (s *Service) relocateProjectOutputRecords() int {
	outputsRoot := s.projectOutputsDir()
	entries, err := os.ReadDir(outputsRoot)
	if err != nil {
		return 0
	}
	relocated := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		oldRecPath := filepath.Join(outputsRoot, entry.Name())
		raw, err := os.ReadFile(oldRecPath)
		if err != nil {
			continue
		}
		var oldDir string
		if json.Unmarshal(raw, &oldDir) != nil || strings.TrimSpace(oldDir) == "" {
			continue
		}
		if st, err := os.Stat(oldDir); err == nil && st.IsDir() {
			continue
		}
		newDirRaw, ok := settings.RelocatePathInsideDataDir(oldDir, s.dataRoot)
		if !ok {
			continue
		}
		newDir, err := canonicalDir(newDirRaw)
		if err != nil {
			continue
		}
		if err := s.recordProjectOutput(newDir); err != nil {
			continue
		}
		newRecName := projectOutputRecordName(newDir)
		if !strings.EqualFold(newRecName, entry.Name()) {
			_ = os.Remove(oldRecPath)
		}
		relocated++
	}
	return relocated
}

func (s *Service) relocateFastbootProjectRecords() int {
	recordsDir := filepath.Join(s.dataRoot, fastbootProjectsDir)
	entries, err := os.ReadDir(recordsDir)
	if err != nil {
		return 0
	}
	relocated := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		oldRecPath := filepath.Join(recordsDir, entry.Name())
		raw, err := os.ReadFile(oldRecPath)
		if err != nil {
			continue
		}
		var rec fastbootProjectRecord
		if json.Unmarshal(raw, &rec) != nil || rec.SchemaVersion != 1 || strings.TrimSpace(rec.Directory) == "" {
			continue
		}
		if st, err := os.Stat(rec.Directory); err == nil && st.IsDir() {
			continue
		}
		newDirRaw, ok := settings.RelocatePathInsideDataDir(rec.Directory, s.dataRoot)
		if !ok {
			continue
		}
		newDir, err := canonicalDir(newDirRaw)
		if err != nil {
			continue
		}
		oldID := rec.ID
		newID := strings.TrimSuffix(projectOutputRecordName(newDir), ".json")
		rec.ID = newID
		rec.Directory = newDir
		if rec.Source != "" {
			if _, sErr := os.Stat(rec.Source); os.IsNotExist(sErr) {
				if relocSrc, srcOK := settings.RelocatePathInsideDataDir(rec.Source, s.dataRoot); srcOK {
					if _, s2Err := os.Stat(relocSrc); s2Err == nil {
						rec.Source = relocSrc
					}
				}
			}
		}
		if err := s.saveFastbootProject(rec); err != nil {
			continue
		}
		if !strings.EqualFold(oldID, newID) {
			_ = os.Remove(oldRecPath)
		}
		s.relocateFastbootProjectBaseline(oldID, newID, rec.Source)
		_ = s.recordProjectOutput(newDir)
		relocated++
	}
	return relocated
}

func (s *Service) relocateFastbootProjectBaseline(oldID, newID, newSource string) {
	if strings.TrimSpace(oldID) == "" || strings.TrimSpace(newID) == "" {
		return
	}
	oldDir := filepath.Join(s.dataRoot, "fastboot-reports", "project-"+oldID)
	oldFile := filepath.Join(oldDir, "original-baseline.json")
	raw, err := os.ReadFile(oldFile)
	if err != nil {
		return
	}
	var baseline fastbootProjectBaseline
	if json.Unmarshal(raw, &baseline) != nil || baseline.SchemaVersion != 1 {
		return
	}
	baseline.ProjectID = newID
	if strings.TrimSpace(newSource) != "" {
		baseline.Source = newSource
	}
	export := s.fastbootBaselineExport(baseline)
	if err := os.MkdirAll(export.ReportDir, 0o755); err != nil {
		return
	}
	updated, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(export.ReportPath, updated, 0o644); err != nil {
		return
	}
	if !strings.EqualFold(oldID, newID) {
		_ = os.RemoveAll(oldDir)
	}
}

func formatProjectRelocationNotice(count int) string {
	return fmt.Sprintf("检测到程序目录已移动，已自动重定位 %d 条工程与分区上下文记录，原有解包工程可直接继续编辑与回打包。", count)
}
