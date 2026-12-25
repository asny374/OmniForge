package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

const fastbootProjectsDir = "fastboot-projects"

type fastbootProjectSummary struct {
	ID         string `json:"id"`
	Directory  string `json:"directory"`
	Source     string `json:"source"`
	CreatedAt  string `json:"createdAt"`
	ImageCount int    `json:"imageCount"`
}

type fastbootProjectImage struct {
	Image        fastboot.Image `json:"image"`
	RelativePath string         `json:"relativePath"`
	SHA256       string         `json:"sha256"`
	Filesystem   string         `json:"filesystem,omitempty"`
}

type fastbootProjectRecord struct {
	fastbootProjectSummary
	SchemaVersion int                    `json:"schemaVersion"`
	SourceSHA256  string                 `json:"sourceSha256"`
	Images        []fastbootProjectImage `json:"images"`
}

type fastbootProjectImageStatus struct {
	fastbootProjectImage
	Path      string `json:"path"`
	Available bool   `json:"available"`
}

type fastbootProjectStatus struct {
	fastbootProjectSummary
	SourceSHA256    string                       `json:"sourceSha256"`
	SourceAvailable bool                         `json:"sourceAvailable"`
	Images          []fastbootProjectImageStatus `json:"images"`
}

func (s *Service) ImportFastbootProject(previewID string, members []string, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(members) == 0 || len(members) > len(preview.Images) {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包并勾选要导入的分区。", previewID))
	}
	if err := s.checkFirmwareHash(preview.Source, preview.SHA256); err != nil {
		return errResp[string](s.logger, "hashes", err)
	}
	wanted := make(map[string]bool, len(members))
	for _, member := range members {
		if wanted[member] {
			return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "勾选的分区重复。", member))
		}
		wanted[member] = true
	}
	selected := make([]fastboot.Image, 0, len(members))
	var required uint64
	for _, image := range preview.Images {
		if wanted[image.Member] {
			if image.Bytes <= 0 || !validFastbootProjectImageName(image) || required > ^uint64(0)-uint64(image.Bytes) {
				return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "分区名称或大小无法用于工程导入。", image.Member))
			}
			required += uint64(image.Bytes)
			selected = append(selected, image)
		}
	}
	if len(selected) != len(members) {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "选择包含预览中找不到的分区。", previewID))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("fastboot_import", "导入线刷包工程 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := s.checkFirmwareHash(preview.Source, preview.SHA256); err != nil {
			return nil, err
		}
		return s.importFastbootProject(ctx, rep, preview, selected, outputRoot, required)
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}

func (s *Service) importFastbootProject(ctx context.Context, rep taskqueue.Reporter, preview fastboot.Preview, selected []fastboot.Image, outputRoot string, required uint64) (fastbootProjectStatus, error) {
	if err := os.MkdirAll(outputRoot, 0755); err != nil {
		return fastbootProjectStatus{}, err
	}
	root, err := canonicalDir(outputRoot)
	if err != nil {
		return fastbootProjectStatus{}, err
	}
	space, err := sysinfo.QueryDiskSpace(root)
	if err != nil {
		return fastbootProjectStatus{}, err
	}
	if required > space.FreeBytes {
		return fastbootProjectStatus{}, apperr.New(apperr.CodeInsufficientSpace, "所选工程目录的磁盘空间不足。", fmt.Sprintf("need=%d available=%d", required, space.FreeBytes))
	}
	dir, err := createReadableDir(root, "线刷包导入", romWorkspaceLabel(preview.Source))
	if err != nil {
		return fastbootProjectStatus{}, err
	}
	registry := projectOutputRecordName(dir)
	complete := false
	defer func() {
		if !complete && removeProjectOutput(dir) == nil {
			s.removeProjectOutputRecord(dir)
		}
	}()
	if err := s.recordProjectOutput(dir); err != nil {
		return fastbootProjectStatus{}, err
	}
	record := fastbootProjectRecord{SchemaVersion: 1, SourceSHA256: preview.SHA256, Images: make([]fastbootProjectImage, len(selected)),
		fastbootProjectSummary: fastbootProjectSummary{ID: strings.TrimSuffix(registry, ".json"), Directory: dir,
			Source: preview.Source, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), ImageCount: len(selected)}}
	indices := make(map[string]int, len(selected))
	for index, image := range selected {
		indices[image.Member] = index
	}
	stage := filepath.Join(dir, ".importing")
	rep.Report(1, "正在读取勾选的分区并核对原包指纹")
	err = fastboot.ExtractSelection(ctx, preview, selected, func(percent int) {
		rep.Report(1+0.96*float64(percent), "正在读取勾选的分区并核对原包指纹")
	}, func(image fastboot.Image, body io.Reader) error {
		index := indices[image.Member]
		file := filepath.Join(stage, filepath.FromSlash(fastbootProjectImagePath(index, image.Name)))
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			return err
		}
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		hash := sha256.New()
		count, copyErr := io.Copy(io.MultiWriter(out, hash), body)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if count != image.Bytes {
			return apperr.New(apperr.CodeCorruptedInput, "提取的分区长度与包头不一致。", image.Member)
		}
		entry := fastbootProjectImage{Image: image, RelativePath: fastbootProjectImagePath(index, image.Name), SHA256: hex.EncodeToString(hash.Sum(nil))}
		if !strings.EqualFold(image.Name, "super.img") {
			if summary, err := imgengine.InspectImage(file); err == nil {
				entry.Filesystem = summary.Filesystem
			}
		}
		record.Images[index] = entry
		return nil
	})
	if err != nil {
		return fastbootProjectStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return fastbootProjectStatus{}, err
	}
	if err := os.Rename(filepath.Join(stage, "partitions"), filepath.Join(dir, "partitions")); err != nil {
		return fastbootProjectStatus{}, err
	}
	if err := os.Remove(stage); err != nil {
		return fastbootProjectStatus{}, err
	}
	if err := s.saveFastbootProject(record); err != nil {
		return fastbootProjectStatus{}, err
	}
	complete = true
	s.logger.Info("fastboot", "已导入线刷包工程", fmt.Sprintf("source=%s directory=%s images=%d sha256=%s", record.Source, dir, len(selected), record.SourceSHA256))
	return describeFastbootProject(record), nil
}

func validFastbootProjectImageName(image fastboot.Image) bool {
	return image.Name == path.Base(image.Member) && filepath.IsLocal(image.Name) && filepath.Base(image.Name) == image.Name &&
		strings.HasSuffix(strings.ToLower(image.Name), ".img")
}

func fastbootProjectImagePath(index int, name string) string {
	return path.Join("partitions", fmt.Sprintf("%04d", index+1), name)
}

func isFastbootProjectDigest(raw string) bool {
	if len(raw) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func (s *Service) saveFastbootProject(record fastbootProjectRecord) error {
	dir := filepath.Join(s.dataRoot, fastbootProjectsDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".import-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(record)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, record.ID+".json"))
}

func (s *Service) readFastbootProject(id string) (fastbootProjectRecord, error) {
	if !isFastbootProjectDigest(id) {
		return fastbootProjectRecord{}, apperr.New(apperr.CodeInvalidPath, "请选择有效的线刷包工程。", id)
	}
	data, err := os.ReadFile(filepath.Join(s.dataRoot, fastbootProjectsDir, id+".json"))
	if err != nil {
		return fastbootProjectRecord{}, apperr.Wrap(apperr.CodeContextMissing, "找不到线刷包工程记录。", id, err)
	}
	var record fastbootProjectRecord
	if err := json.Unmarshal(data, &record); err != nil || record.SchemaVersion != 1 || record.ID != id ||
		!filepath.IsAbs(record.Directory) || !(strings.HasPrefix(filepath.Base(record.Directory), "线刷包导入-") || strings.HasPrefix(filepath.Base(record.Directory), "线刷包导入_")) ||
		!projectOutputName.MatchString(filepath.Base(record.Directory)) || projectOutputRecordName(record.Directory) != id+".json" ||
		!filepath.IsAbs(record.Source) || !isFastbootProjectDigest(record.SourceSHA256) || len(record.Images) == 0 || len(record.Images) != record.ImageCount {
		return fastbootProjectRecord{}, apperr.Wrap(apperr.CodeConfigParseFailed, "线刷包工程记录不完整或格式不受支持。", id, err)
	}
	for index, image := range record.Images {
		if !validFastbootProjectImageName(image.Image) || image.Image.Bytes <= 0 || !isFastbootProjectDigest(image.SHA256) ||
			image.RelativePath != fastbootProjectImagePath(index, image.Image.Name) {
			return fastbootProjectRecord{}, apperr.New(apperr.CodeConfigParseFailed, "线刷包工程的分区记录不完整。", id)
		}
	}
	return record, nil
}

func describeFastbootProject(record fastbootProjectRecord) fastbootProjectStatus {
	status := fastbootProjectStatus{fastbootProjectSummary: record.fastbootProjectSummary,
		SourceSHA256: record.SourceSHA256, Images: make([]fastbootProjectImageStatus, 0, len(record.Images))}
	if info, err := os.Stat(record.Source); err == nil && info.Mode().IsRegular() {
		status.SourceAvailable = true
	}
	for _, image := range record.Images {
		entry := fastbootProjectImageStatus{fastbootProjectImage: image, Path: filepath.Join(record.Directory, filepath.FromSlash(image.RelativePath))}
		if info, err := os.Lstat(entry.Path); err == nil && info.Mode().IsRegular() && info.Size() == image.Image.Bytes {
			actual, err := filepath.EvalSymlinks(entry.Path)
			entry.Available = err == nil && pathIdentity(actual) == pathIdentity(entry.Path)
		}
		status.Images = append(status.Images, entry)
	}
	return status
}

func (s *Service) ListFastbootProjects() Response[[]fastbootProjectSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	entries, err := os.ReadDir(filepath.Join(s.dataRoot, fastbootProjectsDir))
	if err != nil && !os.IsNotExist(err) {
		return errResp[[]fastbootProjectSummary](s.logger, "fastboot", err)
	}
	projects := []fastbootProjectSummary{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		record, err := s.readFastbootProject(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			s.logger.Warn("fastboot", apperr.AsError(err).Code, "跳过无法读取的线刷包工程记录", entry.Name())
			continue
		}
		projects = append(projects, record.fastbootProjectSummary)
	}
	slices.SortFunc(projects, func(a, b fastbootProjectSummary) int { return strings.Compare(b.CreatedAt, a.CreatedAt) })
	return okResp(projects)
}

func (s *Service) OpenFastbootProject(id string) Response[fastbootProjectStatus] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	record, err := s.readFastbootProject(id)
	if err != nil {
		return errResp[fastbootProjectStatus](s.logger, "fastboot", err)
	}
	root, err := canonicalDir(record.Directory)
	if err != nil || pathIdentity(root) != pathIdentity(record.Directory) {
		return errResp[fastbootProjectStatus](s.logger, "fastboot", apperr.Wrap(apperr.CodeContextMissing, "工程目录已移走或无法打开。", record.Directory, err))
	}
	return okResp(describeFastbootProject(record))
}

func (s *Service) PreviewFastbootProject(id string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	record, err := s.readFastbootProject(id)
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return s.submitFastbootPreview(record.Source, record.SourceSHA256)
}
