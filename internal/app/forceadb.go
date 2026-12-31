package app

import (
	"context"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/forceadb"
)

// ListForceADBPresets returns all built-in Force ADB debug injection presets.
func (s *Service) ListForceADBPresets() Response[[]forceadb.PresetSpec] {
	return okResp(forceadb.BuiltinPresets())
}

// ApplyForceADB applies a Force ADB preset to an unpacked worktree, ramdisk, or exports a lossless Magisk module ZIP.
func (s *Service) ApplyForceADB(req forceadb.ApplyRequest) Response[forceadb.ApplyResult] {
	if req.ExportAsModule && strings.TrimSpace(req.OutputDir) == "" {
		req.OutputDir = s.settingsMgr.Get().Paths.ProjectsDir
	}
	if !req.ExportAsModule && strings.TrimSpace(req.WorkTreeDir) != "" {
		s.workspaceMu.RLock()
		defer s.workspaceMu.RUnlock()
		unlock, writeErr := s.lockProjectForWrite(req.WorkTreeDir)
		if writeErr != nil {
			return errResp[forceadb.ApplyResult](s.logger, "project", writeErr)
		}
		defer unlock()
	}
	res, err := forceadb.Apply(req)
	if err != nil {
		return errResp[forceadb.ApplyResult](s.logger, "forceadb", err)
	}
	s.logger.Info("forceadb", res.Summary, "preset="+string(res.PresetID)+" mode="+res.Mode)
	return okResp(res)
}

// DiagnoseDeviceForceADB reads key ADB/USB properties from a connected device
// to pinpoint whether Force ADB is blocked at the prop layer or USB gadget layer.
func (s *Service) DiagnoseDeviceForceADB(backend, adbPath, serverAddr, serial string) Response[forceadb.ADBLayerDiagnosis] {
	if strings.TrimSpace(serial) == "" {
		return errResp[forceadb.ADBLayerDiagnosis](s.logger, "forceadb", apperr.New(apperr.CodeInvalidPath, "请先选择在线 ADB 设备后再进行强开 ADB 分层体检。", ""))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := s.newADBClient(backend, adbPath, serverAddr)
	info, err := client.ReadDeviceInfo(ctx, serial)
	if err != nil {
		return errResp[forceadb.ADBLayerDiagnosis](s.logger, "forceadb", err)
	}
	props := make(map[string]string, len(info.AllProps))
	for _, p := range info.AllProps {
		props[p.Key] = p.Value
	}
	diag := forceadb.DiagnoseADBProps(props)
	return okResp(diag)
}
