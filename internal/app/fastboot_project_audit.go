package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/taskqueue"
)

type fastbootProjectBaseline struct {
	SchemaVersion int                            `json:"schemaVersion"`
	ProjectID     string                         `json:"projectId"`
	Source        string                         `json:"source"`
	SourceBytes   int64                          `json:"sourceBytes"`
	CheckedAt     string                         `json:"checkedAt"`
	Images        []fastboot.Image               `json:"images"`
	Metadata      fastboot.AVBOverview           `json:"metadata"`
	Content       fastboot.HashAuditReport       `json:"content"`
	Trust         *fastboot.TrustAudit           `json:"trust,omitempty"`
	Super         []fastbootSuperBaseline        `json:"super"`
	Partitions    []fastboot.PartitionInspection `json:"partitions"`
	NoReference   []string                       `json:"noReference"`
	Unchecked     []string                       `json:"unchecked"`
}

type fastbootSuperBaseline struct {
	Member string              `json:"member"`
	Shards []string            `json:"shards,omitempty"`
	Status string              `json:"status"`
	Issue  string              `json:"issue,omitempty"`
	Slots  []fastbootSuperSlot `json:"slots"`
}

type fastbootSuperSlot struct {
	Slot   uint32                        `json:"slot"`
	Status string                        `json:"status"`
	Issue  string                        `json:"issue,omitempty"`
	Layout *superimage.Layout            `json:"layout,omitempty"`
	P4     *precheck.SuperPrecheckReport `json:"p4,omitempty"`
}

type fastbootProjectAuditExport struct {
	fastbootProjectBaseline
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

func (s *Service) RunFastbootProjectAudit(id string, selected *avb.TrustAnchor) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.readFastbootProject(id)
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	root, err := canonicalDir(project.Directory)
	if err != nil || pathIdentity(root) != pathIdentity(project.Directory) {
		return errResp[string](s.logger, "fastboot", apperr.Wrap(apperr.CodeContextMissing, "工程目录已移走或无法打开。", project.Directory, err))
	}
	anchor, err := loadAVBTrustAnchor(selected)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	task, err := s.queue.Submit("fastboot_project_audit", "体检线刷包原包 · "+filepath.Base(project.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.auditFastbootProject(ctx, rep, project, root, anchor)
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(task)
}

func (s *Service) auditFastbootProject(ctx context.Context, rep taskqueue.Reporter, project fastbootProjectRecord, root string, anchor *avb.TrustAnchor) (fastbootProjectAuditExport, error) {
	info, err := os.Stat(project.Source)
	if err != nil || !info.Mode().IsRegular() {
		return fastbootProjectAuditExport{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到工程登记的原线刷包。", project.Source, err)
	}
	rep.Report(2, "正在读取原包的分区清单和 AVB 元数据")
	preview, err := fastboot.InspectWithScratch(ctx, project.Source, root, func(percent int) {
		rep.Report(2+0.43*float64(percent), "正在读取原包的分区清单和 AVB 元数据")
	})
	if err != nil {
		return fastbootProjectAuditExport{}, err
	}
	if preview.SHA256 != project.SourceSHA256 {
		return fastbootProjectAuditExport{}, apperr.New(apperr.CodeCorruptedInput, "工程的原线刷包指纹已变化，体检报告未更新。", project.Source)
	}
	rep.Report(45, "正在核对原包 AVB、super 布局和文件系统权限")
	inspection, err := fastboot.AuditOriginal(ctx, preview, root, func(percent int) {
		rep.Report(45+0.53*float64(percent), "正在核对原包 AVB、super 布局和文件系统权限")
	})
	if err != nil {
		return fastbootProjectAuditExport{}, err
	}
	current, err := os.Stat(project.Source)
	if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() {
		return fastbootProjectAuditExport{}, apperr.Wrap(apperr.CodeCorruptedInput, "体检过程中原包发生变化，体检报告未更新。", project.Source, err)
	}
	baseline := fastbootProjectBaseline{SchemaVersion: 1, ProjectID: project.ID, Source: preview.Source,
		SourceBytes: info.Size(), CheckedAt: time.Now().UTC().Format(time.RFC3339Nano), Images: preview.Images,
		Metadata: preview.AVB, Content: inspection.Content, NoReference: []string{}, Super: buildFastbootSuperBaseline(ctx, inspection.Super),
		Partitions: inspection.Partitions,
		Unchecked:  []string{"设备信任的 AVB 公钥", "设备当前回滚值与厂商 ARB", "真机刷入与启动"}}
	if len(baseline.Super) == 0 {
		baseline.Unchecked = append(baseline.Unchecked, "super 容量与对齐（未发现 super 镜像或编号分片）")
	}
	if anchor == nil {
		baseline.Unchecked = append(baseline.Unchecked, "基于外部可信公钥的包内信任链")
	} else {
		trust := fastboot.AuditTrust(preview.AVB, *anchor)
		baseline.Trust = &trust
	}
	covered := make(map[string]bool, len(preview.AVB.References))
	for _, ref := range preview.AVB.References {
		covered[ref.Member], covered[ref.VBMetaMember] = true, true
	}
	for _, entry := range preview.AVB.VBMeta {
		covered[entry.Member] = true
	}
	for _, image := range preview.Images {
		if !covered[image.Member] {
			baseline.NoReference = append(baseline.NoReference, image.Member)
		}
	}
	if err := ctx.Err(); err != nil {
		return fastbootProjectAuditExport{}, err
	}
	export := s.fastbootBaselineExport(baseline)
	if err := saveFastbootProjectBaseline(ctx, export); err != nil {
		return fastbootProjectAuditExport{}, err
	}
	s.logger.Info("fastboot", "已归档工程的原包体检基线", fmt.Sprintf("project=%s sha256=%s report=%s", project.ID, inspection.Content.ArchiveSHA256, export.ReportPath))
	return export, nil
}

func buildFastbootSuperBaseline(ctx context.Context, supers []fastboot.SuperInspection) []fastbootSuperBaseline {
	baselines := make([]fastbootSuperBaseline, 0, len(supers))
	for _, item := range supers {
		result := fastbootSuperBaseline{Member: item.Member, Shards: item.Shards, Status: "unchecked", Issue: item.Issue, Slots: []fastbootSuperSlot{}}
		complete, readable := 0, 0
		for _, source := range item.Slots {
			slot := fastbootSuperSlot{Slot: source.Slot, Status: "unchecked", Issue: source.Issue, Layout: source.Layout}
			if layout := source.Layout; layout != nil {
				report := precheck.InspectSuper(ctx, precheck.SuperRequest{Layout: *layout, EnableP4: true})
				slot.P4 = &report
				slot.Status, slot.Issue = fastbootSuperSlotStatus(*layout, report)
				readable++
				if slot.Status == "complete" {
					complete++
				}
			}
			result.Slots = append(result.Slots, slot)
		}
		switch {
		case complete > 0 && complete == len(item.Slots):
			result.Status = "complete"
		case readable > 0:
			result.Status = "partial"
		}
		baselines = append(baselines, result)
	}
	return baselines
}

func fastbootSuperSlotStatus(layout superimage.Layout, report precheck.SuperPrecheckReport) (status, issue string) {
	switch {
	case report.UncomparableCount > 0:
		return "partial", "布局已读取。物理设备的总容量与对齐无法比较。"
	case layout.MissingData() > 0:
		return "partial", "已按元数据计算容量与对齐。部分逻辑分区的数据无法从该镜像读取。"
	case uint64(layout.LogicalBytes) < report.DeviceSizeBytes:
		return "partial", "已按元数据计算容量与对齐。镜像未覆盖物理设备声明的完整容量。"
	default:
		return "complete", ""
	}
}

func (s *Service) fastbootBaselineExport(baseline fastbootProjectBaseline) fastbootProjectAuditExport {
	dir := filepath.Join(s.dataRoot, "fastboot-reports", "project-"+baseline.ProjectID)
	return fastbootProjectAuditExport{fastbootProjectBaseline: baseline, ReportDir: dir, ReportPath: filepath.Join(dir, "original-baseline.json")}
}

func saveFastbootProjectBaseline(ctx context.Context, export fastbootProjectAuditExport) error {
	if err := os.MkdirAll(export.ReportDir, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(export.ReportDir, ".audit-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(export.fastbootProjectBaseline)
	closeErr := file.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), export.ReportPath); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存原包体检基线。", export.ReportPath, err)
	}
	return nil
}

func (s *Service) GetFastbootProjectBaseline(id string) Response[*fastbootProjectAuditExport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.readFastbootProject(id)
	if err != nil {
		return errResp[*fastbootProjectAuditExport](s.logger, "fastboot", err)
	}
	file := s.fastbootBaselineExport(fastbootProjectBaseline{ProjectID: id}).ReportPath
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return okResp[*fastbootProjectAuditExport](nil)
	}
	if err != nil {
		return errResp[*fastbootProjectAuditExport](s.logger, "fastboot", err)
	}
	var baseline fastbootProjectBaseline
	if err := json.Unmarshal(data, &baseline); err != nil || baseline.SchemaVersion != 1 || baseline.ProjectID != id ||
		pathIdentity(baseline.Source) != pathIdentity(project.Source) || baseline.Content.ArchiveSHA256 != project.SourceSHA256 {
		return errResp[*fastbootProjectAuditExport](s.logger, "fastboot", apperr.Wrap(apperr.CodeConfigParseFailed, "体检基线与当前工程不符，请重新体检。", file, err))
	}
	export := s.fastbootBaselineExport(baseline)
	return okResp(&export)
}
