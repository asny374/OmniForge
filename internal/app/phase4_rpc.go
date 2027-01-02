package app

import (
	"omniforge/internal/core/fastboot"
)

// GenerateFlashTemplates renders pure-command fastboot/fastbootd scripts and TWRP skeleton templates (REQ-10).
func (s *Service) GenerateFlashTemplates(opts fastboot.FlashTemplateOptions) Response[fastboot.FlashTemplateBundle] {
	return okResp(fastboot.GenerateFlashTemplates(opts))
}

// ExportTwrpSkeletonZip writes a pure-placeholder TWRP flashable zip skeleton to destZipPath (REQ-10).
func (s *Service) ExportTwrpSkeletonZip(opts fastboot.FlashTemplateOptions, destZipPath string) Response[string] {
	out, err := fastboot.ExportTwrpSkeletonZip(opts, destZipPath)
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	s.logger.Info("fastboot", "已导出 TWRP 卡刷骨架 ZIP", out)
	return okResp(out)
}
