// Package forceadb implements safe, minimal-diff Force ADB debug injection presets
// (system eng/userdebug prop, lossless Magisk module export, recovery ramdisk prop.default
// rescue patch, and two-layer prop/USB-gadget diagnostics).
package forceadb

import (
	"archive/zip"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sysinfo"
)

// PresetID identifies a built-in Force ADB strategy.
type PresetID string

const (
	PresetColorOS1516   PresetID = "coloros_15_16"
	PresetHyperOS2      PresetID = "hyperos_2"
	PresetGenericDebug  PresetID = "generic_userdebug"
	PresetRamdiskRescue PresetID = "ramdisk_rescue"
)

// PresetSpec describes one Force ADB preset for the UI.
type PresetSpec struct {
	ID            PresetID          `json:"id"`
	Name          string            `json:"name"`
	Scope         string            `json:"scope"` // worktree | ramdisk | module
	Summary       string            `json:"summary"`
	Warning       string            `json:"warning"`
	SetProps      map[string]string `json:"setProps"`
	DeleteKeys    []string          `json:"deleteKeys,omitempty"`
	NeedsCodename bool              `json:"needsCodename,omitempty"`
}

// BuiltinPresets returns all supported Force ADB presets.
func BuiltinPresets() []PresetSpec {
	return []PresetSpec{
		{
			ID:      PresetColorOS1516,
			Name:    "ColorOS 15/16（eng prop + 移除 lockstate）",
			Scope:   "worktree",
			Summary: "写入核心 ADB 调试属性与 ro.build.type=eng，并自动删除 ro.secureboot.lockstate 防止改完自动退出 USB 调试。",
			Warning: "仅用于调试包！ro.adb.secure=0 会免授权允许任意主机连接 ADB；副作用：部分系统安全补丁日期可能显示异常。",
			SetProps: map[string]string{
				"ro.adb.secure":             "0",
				"ro.debuggable":             "1",
				"ro.build.type":             "eng",
				"persist.sys.usb.config":    "mtp,adb",
				"persist.sys.usb.configfs":  "1",
				"persist.service.adb.enable": "1",
			},
			DeleteKeys: []string{"ro.secureboot.lockstate"},
		},
		{
			ID:      PresetHyperOS2,
			Name:    "澎湃 HyperOS 2.0/2.2（eng prop + 统一机型代号）",
			Scope:   "worktree",
			Summary: "写入 ADB 调试与 eng 属性，同时统一各分区 ro.build.product / ro.product.device 为同一代号，防止 init 拦截启动 adbd。",
			Warning: "仅用于调试包！若不统一代号，澎湃 2.0/2.2 改 eng 可能被 init 拦截导致强开失效。",
			SetProps: map[string]string{
				"ro.adb.secure":            "0",
				"ro.debuggable":            "1",
				"ro.build.type":            "eng",
				"persist.sys.usb.config":   "mtp,adb",
				"persist.sys.usb.configfs": "1",
			},
			NeedsCodename: true,
		},
		{
			ID:      PresetGenericDebug,
			Name:    "通用 userdebug 模式（跨 ROM 调试）",
			Scope:   "worktree",
			Summary: "将各分区 build.type 设为 userdebug 并写入通用 ADB 调试四件套（不改为 eng，兼容性较好）。",
			Warning: "仅用于调试包，切勿将 ro.adb.secure=0 用于公开发布包。",
			SetProps: map[string]string{
				"ro.adb.secure":            "0",
				"ro.debuggable":            "1",
				"ro.build.type":            "userdebug",
				"persist.sys.usb.config":   "mtp,adb",
				"persist.sys.usb.configfs": "1",
			},
		},
		{
			ID:      PresetRamdiskRescue,
			Name:    "Recovery / Boot Ramdisk 急救模式（prop.default）",
			Scope:   "ramdisk",
			Summary: "最小改动原则：仅修改解包 ramdisk 中的 prop.default 追加核心 ADB 四件套，系统不开机时也可在 Recovery 连 ADB 救砖。",
			Warning: "加密 data 无法解密且 MTP 可能不可用，但可通过 ADB 拉日志与操作 /data/media。",
			SetProps: map[string]string{
				"ro.adb.secure":            "0",
				"ro.debuggable":            "1",
				"persist.sys.usb.config":   "mtp,adb",
				"persist.sys.usb.configfs": "1",
			},
		},
	}
}

// GetPreset returns the PresetSpec matching id.
func GetPreset(id PresetID) (PresetSpec, bool) {
	for _, p := range BuiltinPresets() {
		if p.ID == id {
			return p, true
		}
	}
	return PresetSpec{}, false
}

// ApplyRequest configures a Force ADB patch operation.
type ApplyRequest struct {
	PresetID       PresetID `json:"presetId"`
	WorkTreeDir    string   `json:"workTreeDir,omitempty"`    // Unpacked partition worktree or ramdisk dir
	OutputDir      string   `json:"outputDir,omitempty"`      // Used when ExportAsModule is true
	DeviceCodename string   `json:"deviceCodename,omitempty"` // Used by PresetHyperOS2 to unify ro.product.device
	ExportAsModule bool     `json:"exportAsModule,omitempty"` // True -> build lossless Magisk/KSU module ZIP
	PatchInitRC    bool     `json:"patchInitRc,omitempty"`    // Optional init.rc usb configfs trigger in ramdisk mode
	ModuleName     string   `json:"moduleName,omitempty"`
}

// ApplyResult summarizes all files written and properties changed.
type ApplyResult struct {
	PresetID      PresetID `json:"presetId"`
	Mode          string   `json:"mode"` // worktree | ramdisk | module
	ModifiedFiles []string `json:"modifiedFiles,omitempty"`
	OutputZipPath string   `json:"outputZipPath,omitempty"`
	AppliedKeys   []string `json:"appliedKeys"`
	RemovedKeys   []string `json:"removedKeys,omitempty"`
	Summary       string   `json:"summary"`
	SecurityNote  string   `json:"securityNote"`
}

var hyperOSCodenameKeys = []string{
	"ro.build.product",
	"ro.product.device",
	"ro.product.system.device",
	"ro.product.vendor.device",
	"ro.product.product.device",
	"ro.product.odm.device",
	"ro.product.system_ext.device",
}

// Apply executes Force ADB injection in worktree, ramdisk, or lossless Magisk module ZIP mode.
func Apply(req ApplyRequest) (ApplyResult, error) {
	spec, ok := GetPreset(req.PresetID)
	if !ok {
		return ApplyResult{}, apperr.New(apperr.CodeInvalidPath, "不支持的强开 ADB 预设类型。", string(req.PresetID))
	}

	props := make(map[string]string, len(spec.SetProps)+len(hyperOSCodenameKeys))
	for k, v := range spec.SetProps {
		props[k] = v
	}
	codename := strings.TrimSpace(req.DeviceCodename)
	if req.PresetID == PresetHyperOS2 && codename != "" {
		for _, ck := range hyperOSCodenameKeys {
			props[ck] = codename
		}
	}

	appliedKeys := make([]string, 0, len(props))
	for k := range props {
		appliedKeys = append(appliedKeys, k)
	}
	slices.Sort(appliedKeys)

	const secNote = "安全警告：ro.adb.secure=0 将免授权开放 ADB 连接，仅限本地调试/救砖使用，切勿用于公开发布包！"

	// Mode 1: Lossless Magisk / KSU / APatch module ZIP
	if req.ExportAsModule {
		if req.PresetID == PresetRamdiskRescue {
			return ApplyResult{}, apperr.New(apperr.CodeInvalidPath, "Recovery / Ramdisk 急救模式必须直接写入解包后的 ramdisk 目录，不能导出为系统模块。", "")
		}
		outDir := strings.TrimSpace(req.OutputDir)
		if outDir == "" {
			return ApplyResult{}, apperr.New(apperr.CodeInvalidPath, "导出强开 ADB 模块需要指定输出目录。", "")
		}
		zipPath, err := writeForceADBModuleZIP(outDir, spec, props, req.ModuleName)
		if err != nil {
			return ApplyResult{}, err
		}
		return ApplyResult{
			PresetID:      req.PresetID,
			Mode:          "module",
			OutputZipPath: zipPath,
			AppliedKeys:   appliedKeys,
			Summary:       fmt.Sprintf("已生成强开 ADB 无损模块（%d 项属性）：%s", len(appliedKeys), filepath.Base(zipPath)),
			SecurityNote:  secNote,
		}, nil
	}

	root := strings.TrimSpace(req.WorkTreeDir)
	if root == "" {
		return ApplyResult{}, apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工作树或 ramdisk 目录。", "")
	}
	cleanRoot := filepath.Clean(root)
	st, err := os.Stat(cleanRoot)
	if err != nil || !st.IsDir() {
		return ApplyResult{}, apperr.Wrap(apperr.CodeFileNotFound, "指定的目标目录不存在或不是文件夹。", cleanRoot, err)
	}

	// Mode 2: Recovery / Boot ramdisk rescue patch
	if req.PresetID == PresetRamdiskRescue {
		return patchRamdiskRescue(cleanRoot, props, appliedKeys, req.PatchInitRC, secNote)
	}

	// Mode 3: Unpacked system/vendor/product worktree .prop injection
	propFiles, err := discoverPropFiles(cleanRoot)
	if err != nil {
		return ApplyResult{}, err
	}
	if len(propFiles) == 0 {
		return ApplyResult{}, apperr.New(apperr.CodeFileNotFound, "目标目录中未找到 build.prop / default.prop 文件，请确认选择的是已解包分区工作树。", cleanRoot)
	}

	var modified []string
	var removedSet []string
	for _, pf := range propFiles {
		changed, delHit, pErr := patchPropFile(cleanRoot, pf, props, spec.DeleteKeys)
		if pErr != nil {
			return ApplyResult{}, pErr
		}
		if changed {
			modified = append(modified, pf)
		}
		for _, dk := range delHit {
			if !slices.Contains(removedSet, dk) {
				removedSet = append(removedSet, dk)
			}
		}
	}

	return ApplyResult{
		PresetID:      req.PresetID,
		Mode:          "worktree",
		ModifiedFiles: modified,
		AppliedKeys:   appliedKeys,
		RemovedKeys:   removedSet,
		Summary:       fmt.Sprintf("已按「%s」修补 %d 个 prop 文件（写入 %d 项，删除 %d 项）", spec.Name, len(modified), len(appliedKeys), len(removedSet)),
		SecurityNote:  secNote,
	}, nil
}

func looksLikeRamdiskDir(dir string) bool {
	markers := []string{
		"prop.default",
		"default.prop",
		"init",
		"init.rc",
		filepath.Join("system", "etc", "prop.default"),
		filepath.Join("system", "etc", "ramdisk"),
	}
	for _, m := range markers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return true
		}
	}
	if matches, err := filepath.Glob(filepath.Join(dir, "fstab.*")); err == nil && len(matches) > 0 {
		return true
	}
	return false
}

func patchRamdiskRescue(ramdiskDir string, props map[string]string, appliedKeys []string, patchInitRC bool, secNote string) (ApplyResult, error) {
	if !looksLikeRamdiskDir(ramdiskDir) {
		return ApplyResult{}, apperr.New(apperr.CodeInvalidPath,
			"所选目录看起来不是已解包的 Boot / Recovery Ramdisk 目录（未找到 prop.default / default.prop / init / init.rc / fstab.*）。请先解包 boot.img 或 vendor_boot.img 后选择其 ramdisk 子目录。",
			ramdiskDir)
	}
	candidates := []string{
		filepath.Join(ramdiskDir, "prop.default"),
		filepath.Join(ramdiskDir, "default.prop"),
		filepath.Join(ramdiskDir, "system", "etc", "prop.default"),
	}
	target := ""
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			target = c
			break
		}
	}
	if target == "" {
		// Create prop.default at ramdisk root if absent
		target = filepath.Join(ramdiskDir, "prop.default")
	}

	changed, _, err := patchPropFile(ramdiskDir, target, props, nil)
	if err != nil {
		return ApplyResult{}, err
	}
	var modified []string
	if changed {
		modified = append(modified, target)
	}

	if patchInitRC {
		initRC := filepath.Join(ramdiskDir, "init.rc")
		if sErr := safepath.EnsureSafeTarget(ramdiskDir, initRC); sErr != nil {
			return ApplyResult{}, apperr.Wrap(apperr.CodeInvalidPath, "init.rc 路径越界或为符号链接/联接点，已拒绝修补。", initRC, sErr)
		}
		if raw, rErr := os.ReadFile(initRC); rErr == nil {
			text := string(raw)
			const marker = "# OmniForge Force-ADB USB configfs trigger"
			if !strings.Contains(text, marker) {
				snippet := "\n" + marker + "\non property:sys.usb.configfs=1\n    setprop sys.usb.config mtp,adb\n"
				if wErr := safepath.WriteFileInRoot(ramdiskDir, initRC, []byte(text+snippet), 0o644); wErr != nil {
					return ApplyResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入 init.rc 失败。", initRC, wErr)
				}
				modified = append(modified, initRC)
			}
		}
	}

	return ApplyResult{
		PresetID:      PresetRamdiskRescue,
		Mode:          "ramdisk",
		ModifiedFiles: modified,
		AppliedKeys:   appliedKeys,
		Summary:       fmt.Sprintf("已完成 Recovery/Boot Ramdisk 急救修补（更新 %d 个文件，最小改动原则）", len(modified)),
		SecurityNote:  secNote,
	}, nil
}

func discoverPropFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != root {
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if safepath.EnsureSafeTarget(root, p) != nil {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		if base == "build.prop" || base == "default.prop" || base == "prop.default" {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "扫描工作树 prop 文件失败。", root, err)
	}
	slices.Sort(out)
	return out, nil
}

func patchPropFile(rootDir, filePath string, setProps map[string]string, deleteKeys []string) (changed bool, deleted []string, err error) {
	if sErr := safepath.EnsureSafeTarget(rootDir, filePath); sErr != nil {
		return false, nil, apperr.Wrap(apperr.CodeInvalidPath, "prop 目标路径越界或为符号链接/联接点，已拒绝读写。", filePath, sErr)
	}
	raw, rErr := os.ReadFile(filePath)
	if rErr != nil && !os.IsNotExist(rErr) {
		return false, nil, apperr.Wrap(apperr.CodeInvalidPath, "读取 prop 文件失败。", filePath, rErr)
	}
	delMap := make(map[string]bool, len(deleteKeys))
	for _, dk := range deleteKeys {
		delMap[strings.TrimSpace(dk)] = true
	}

	lines := []string{}
	if len(raw) > 0 {
		lines = strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	}
	seen := make(map[string]bool, len(setProps))
	outLines := make([]string, 0, len(lines)+len(setProps))

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if k, v, ok := strings.Cut(trimmed, "="); ok {
				key := strings.TrimSpace(k)
				if delMap[key] {
					changed = true
					deleted = append(deleted, key)
					continue
				}
				if newVal, wantsSet := setProps[key]; wantsSet {
					seen[key] = true
					if strings.TrimSpace(v) != newVal {
						changed = true
					}
					outLines = append(outLines, key+"="+newVal)
					continue
				}
			}
		}
		outLines = append(outLines, line)
	}

	var missingKeys []string
	for k := range setProps {
		if !seen[k] {
			missingKeys = append(missingKeys, k)
		}
	}
	slices.Sort(missingKeys)
	if len(missingKeys) > 0 {
		changed = true
		if len(outLines) > 0 && strings.TrimSpace(outLines[len(outLines)-1]) != "" {
			outLines = append(outLines, "")
		}
		outLines = append(outLines, "# OmniForge Force-ADB Debug Properties")
		for _, k := range missingKeys {
			outLines = append(outLines, k+"="+setProps[k])
		}
	}

	if !changed {
		return false, nil, nil
	}
	body := strings.TrimRight(strings.Join(outLines, "\n"), "\n") + "\n"
	if err := safepath.WriteFileInRoot(rootDir, filePath, []byte(body), 0o644); err != nil {
		return false, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "写入 prop 文件失败。", filePath, err)
	}
	return true, deleted, nil
}

func writeForceADBModuleZIP(outDir string, spec PresetSpec, props map[string]string, customName string) (string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法创建模块输出目录。", outDir, err)
	}
	name := strings.TrimSpace(customName)
	if name == "" {
		name = "OmniForge Force-ADB Debug (" + string(spec.ID) + ")"
	}
	modID := "omniforge_force_adb_" + strings.ReplaceAll(string(spec.ID), "-", "_")
	f, dst, _, err := sysinfo.ReserveUniqueFile(filepath.Join(outDir, modID+".zip"), 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建强开 ADB 模块 ZIP 失败。", filepath.Join(outDir, modID+".zip"), err)
	}

	var keys []string
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var propBuf strings.Builder
	propBuf.WriteString("# OmniForge Force-ADB Module (DEBUG ONLY - DO NOT DISTRIBUTE AS RELEASE)\n")
	for _, k := range keys {
		propBuf.WriteString(k + "=" + props[k] + "\n")
	}

	moduleProp := fmt.Sprintf("id=%s\nname=%s\nversion=v1.0-%s\nversionCode=1\nauthor=OmniForge\ndescription=%s\n",
		modID, name, time.Now().Format("20060102"), spec.Summary)

	updateBinary := `#!/sbin/sh
umask 022
ui_print() { echo "$1"; }
OUTFD=$2
ZIPFILE=$3
MODPATH=/data/adb/modules_update/` + modID + `
mkdir -p "$MODPATH"
unzip -o "$ZIPFILE" -x 'META-INF/*' -d "$MODPATH" >&2
chmod 0644 "$MODPATH/module.prop" "$MODPATH/system.prop"
`
	customizeSh := "#!/system/bin/sh\nui_print \"[OmniForge] Installing Force-ADB Debug Module (DEBUG ONLY)\"\n"

	zw := zip.NewWriter(f)
	entries := []struct {
		name string
		body string
	}{
		{"META-INF/com/google/android/update-binary", updateBinary},
		{"META-INF/com/google/android/updater-script", "#MAGISK\n"},
		{"customize.sh", customizeSh},
		{"module.prop", moduleProp},
		{"system.prop", propBuf.String()},
	}
	for _, e := range entries {
		w, cErr := zw.Create(e.name)
		if cErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(dst)
			return "", cErr
		}
		if _, wErr := w.Write([]byte(e.body)); wErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(dst)
			return "", wErr
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return dst, nil
}

// ADBLayerDiagnosis summarizes the two-layer (prop layer vs USB gadget layer) Force ADB check.
type ADBLayerDiagnosis struct {
	Status       string            `json:"status"` // ok | prop_blocked | gadget_blocked | unknown
	Summary      string            `json:"summary"`
	CheckedProps map[string]string `json:"checkedProps"`
	Findings     []string          `json:"findings"`
	Suggestions  []string          `json:"suggestions"`
}

// DiagnoseADBProps inspects device getprop values and diagnoses whether ADB failure lies
// in the prop layer (adbd not enabled) or the USB gadget enumeration layer (Chapter 7.3).
func DiagnoseADBProps(props map[string]string) ADBLayerDiagnosis {
	get := func(k string) string {
		if props == nil {
			return ""
		}
		return strings.TrimSpace(props[k])
	}
	checked := map[string]string{
		"ro.build.type":            get("ro.build.type"),
		"ro.debuggable":            get("ro.debuggable"),
		"ro.adb.secure":            get("ro.adb.secure"),
		"persist.sys.usb.config":   get("persist.sys.usb.config"),
		"persist.sys.usb.configfs": get("persist.sys.usb.configfs"),
		"sys.usb.config":           get("sys.usb.config"),
		"sys.usb.state":            get("sys.usb.state"),
		"init.svc.adbd":            get("init.svc.adbd"),
		"ro.secureboot.lockstate":  get("ro.secureboot.lockstate"),
	}

	var findings, suggestions []string
	propIssue := false
	gadgetIssue := false

	if checked["ro.debuggable"] != "1" {
		propIssue = true
		findings = append(findings, fmt.Sprintf("prop 层：ro.debuggable=%q（期望为 1）", checked["ro.debuggable"]))
		suggestions = append(suggestions, "在系统 build.prop / 模块 system.prop 或 ramdisk prop.default 中设置 ro.debuggable=1。")
	}
	if checked["ro.adb.secure"] == "1" {
		findings = append(findings, "prop 层：ro.adb.secure=1（需屏幕点允许授权；无屏/卡开机时无法授权）")
		suggestions = append(suggestions, "调试包可临时设置 ro.adb.secure=0（发布包切勿开启）。")
	}
	if !strings.Contains(strings.ToLower(checked["persist.sys.usb.config"]), "adb") {
		propIssue = true
		findings = append(findings, fmt.Sprintf("prop 层：persist.sys.usb.config=%q 未包含 adb", checked["persist.sys.usb.config"]))
		suggestions = append(suggestions, "设置 persist.sys.usb.config=mtp,adb 与 persist.sys.usb.configfs=1。")
	}
	if strings.EqualFold(checked["ro.secureboot.lockstate"], "locked") {
		findings = append(findings, "prop 层：检测到 ro.secureboot.lockstate=locked（ColorOS 等系统可能自动关闭 USB 调试）")
		suggestions = append(suggestions, "ColorOS 强开调试包请删除 ro.secureboot.lockstate=locked。")
	}
	if checked["init.svc.adbd"] != "" && checked["init.svc.adbd"] != "running" {
		propIssue = true
		findings = append(findings, fmt.Sprintf("服务层：init.svc.adbd=%q（adbd 守护进程未运行）", checked["init.svc.adbd"]))
		suggestions = append(suggestions, "澎湃 2.0/2.2 请确认各分区 ro.build.product / ro.product.device 代号一致，避免 init 拦截 adbd。")
	}
	if checked["init.svc.adbd"] == "running" && checked["sys.usb.state"] != "" && !strings.Contains(strings.ToLower(checked["sys.usb.state"]), "adb") {
		gadgetIssue = true
		findings = append(findings, fmt.Sprintf("USB Gadget 层：adbd 已运行，但 sys.usb.state=%q 未枚举出 adb 接口", checked["sys.usb.state"]))
		suggestions = append(suggestions, "检查 init.usb.configfs.rc / vendor init 中的 USB gadget 切换规则，确认 sys.usb.configfs=1 触发 setprop sys.usb.config mtp,adb。")
	}

	status := "ok"
	summary := "Prop 层与 USB Gadget 层均正常：adbd 运行中且 USB 已包含 adb 接口。"
	if propIssue {
		status = "prop_blocked"
		summary = "诊断结果：卡在 Prop / adbd 启动层（adbd 未按预期拉起或调试属性未生效）。"
	} else if gadgetIssue {
		status = "gadget_blocked"
		summary = "诊断结果：Prop 层正常、adbd 已运行，但卡在 USB Gadget 枚举层（主机端未枚举出 ADB 接口）。"
	} else if len(props) == 0 {
		status = "unknown"
		summary = "未读取到设备属性，请先选择在线 ADB 设备并读取设备信息。"
	}
	return ADBLayerDiagnosis{
		Status:       status,
		Summary:      summary,
		CheckedProps: checked,
		Findings:     findings,
		Suggestions:  suggestions,
	}
}
