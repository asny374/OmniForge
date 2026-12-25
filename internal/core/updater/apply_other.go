//go:build !windows

package updater

import "omniforge/internal/core/apperr"

// LaunchInPlaceApply is supported on Windows desktop builds only.
func LaunchInPlaceApply(_ ApplyPlan) error {
	return apperr.New(apperr.CodeBlocked, "原地自动替换仅支持 Windows 桌面版本，请手动下载更新包替换。", "non-windows host")
}
