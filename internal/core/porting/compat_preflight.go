package porting

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/superimage"
)

// CompatSuperGroup summarizes one logical partition group inside super.img.
type CompatSuperGroup struct {
	Name       string   `json:"name"`
	MaxBytes   int64    `json:"maxBytes"`
	UsedBytes  int64    `json:"usedBytes"`
	Partitions []string `json:"partitions"`
}

// CompatSourceProfile holds hard, verifiable metadata extracted from a donor or base package/directory.
type CompatSourceProfile struct {
	Role                 string             `json:"role"` // donor | base
	SourcePath           string             `json:"sourcePath"`
	Kind                 string             `json:"kind"`
	Model                string             `json:"model,omitempty"`
	Device               string             `json:"device,omitempty"`
	Brand                string             `json:"brand,omitempty"`
	Manufacturer         string             `json:"manufacturer,omitempty"`
	AndroidRelease       string             `json:"androidRelease,omitempty"`
	SDKVersion           int                `json:"sdkVersion,omitempty"`
	Incremental          string             `json:"incremental,omitempty"`
	SecurityPatch        string             `json:"securityPatch,omitempty"`
	Fingerprint          string             `json:"fingerprint,omitempty"`
	KernelVersion        string             `json:"kernelVersion,omitempty"`
	IsGKI                bool               `json:"isGki"`
	BootHeaderVersion    uint32             `json:"bootHeaderVersion,omitempty"`
	BootAVBProps         map[string]string  `json:"bootAvbProps,omitempty"`
	ABType               string             `json:"abType"` // A/B | A-only | unknown
	DynamicPartitions    bool               `json:"dynamicPartitions"`
	SuperPhysicalBytes   int64              `json:"superPhysicalBytes,omitempty"`
	SuperGroups          []CompatSuperGroup `json:"superGroups,omitempty"`
	PayloadKind          string             `json:"payloadKind"` // full | incremental | none
	PayloadPartialUpdate bool               `json:"payloadPartialUpdate,omitempty"`
	PayloadReasons       []string           `json:"payloadReasons,omitempty"`
	ErofsAlgos           []string           `json:"erofsAlgos,omitempty"`
	ErofsAlgoSource      string             `json:"erofsAlgoSource,omitempty"`
	HasVendorRamdisk     bool               `json:"hasVendorRamdisk"`
	VendorBootVersion    uint32             `json:"vendorBootVersion,omitempty"`
	FstabLocations       []string           `json:"fstabLocations,omitempty"`
	FstabFormats         []string           `json:"fstabFormats,omitempty"`
	PartitionCount       int                `json:"partitionCount"`
	FieldSources         map[string]string  `json:"fieldSources,omitempty"`
}

// CompatCheckItem represents one structured pass/warn/fail compatibility finding with provenance.
type CompatCheckItem struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Title       string `json:"title"`
	Status      string `json:"status"` // pass | warn | fail
	Evidence    string `json:"evidence"`
	SourceField string `json:"sourceField,omitempty"`
	ActionHint  string `json:"actionHint,omitempty"`
}

// CompatPreflightSummary counts check outcomes by severity.
type CompatPreflightSummary struct {
	PassCount int `json:"passCount"`
	WarnCount int `json:"warnCount"`
	FailCount int `json:"failCount"`
}

// CompatPreflightReport is the complete REQ-02 donor/base compatibility preflight output.
type CompatPreflightReport struct {
	GeneratedAt string                 `json:"generatedAt"`
	Donor       *CompatSourceProfile   `json:"donor,omitempty"`
	Base        *CompatSourceProfile   `json:"base,omitempty"`
	Summary     CompatPreflightSummary `json:"summary"`
	Checks      []CompatCheckItem      `json:"checks"`
	Markdown    string                 `json:"markdown"`
}

var (
	reLinuxVer = regexp.MustCompile(`Linux version\s+([0-9]+\.[0-9]+\.[0-9]+[^\s]*)`)
	reGKIKern  = regexp.MustCompile(`(?i)android(1[2-9]|[2-9][0-9])-[0-9]+\.[0-9]+|gki`)
)

// RunCompatPreflight inspects donorPath and/or basePath and produces a deterministic, non-blocking
// compatibility report with source provenance and copyable Markdown table (REQ-02).
func RunCompatPreflight(ctx context.Context, donorPath, basePath string) (CompatPreflightReport, error) {
	donorTrim := strings.TrimSpace(donorPath)
	baseTrim := strings.TrimSpace(basePath)
	if donorTrim == "" && baseTrim == "" {
		return CompatPreflightReport{}, apperr.New(apperr.CodeInvalidPath, "请至少提供一个供体或底包路径以执行兼容性预检。", "")
	}

	report := CompatPreflightReport{
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05"),
		Checks:      []CompatCheckItem{},
	}

	var err error
	if donorTrim != "" {
		prof, pErr := extractCompatProfile(ctx, donorTrim, "donor")
		if pErr != nil {
			return CompatPreflightReport{}, pErr
		}
		report.Donor = &prof
	}
	if baseTrim != "" {
		prof, pErr := extractCompatProfile(ctx, baseTrim, "base")
		if pErr != nil {
			return CompatPreflightReport{}, pErr
		}
		report.Base = &prof
	}

	report.Checks = evaluateCompatChecks(report.Donor, report.Base)
	for _, c := range report.Checks {
		switch c.Status {
		case "pass":
			report.Summary.PassCount++
		case "warn":
			report.Summary.WarnCount++
		case "fail":
			report.Summary.FailCount++
		}
	}
	report.Markdown = renderCompatPreflightMarkdown(report)
	return report, err
}

func extractCompatProfile(ctx context.Context, rawPath, role string) (CompatSourceProfile, error) {
	insp, err := InspectInputSource(ctx, rawPath, role)
	if err != nil {
		return CompatSourceProfile{}, err
	}

	prof := CompatSourceProfile{
		Role:           role,
		SourcePath:     insp.SourcePath,
		Kind:           insp.Kind,
		Model:          insp.Model,
		AndroidRelease: insp.AndroidVersion,
		ABType:         insp.ABType,
		PartitionCount: insp.PartitionCount,
		PayloadKind:    "none",
		FieldSources:   map[string]string{},
	}
	if prof.ABType == "" {
		prof.ABType = "unknown"
	} else {
		prof.FieldSources["abType"] = fmt.Sprintf("InspectInputSource(%s)", filepath.Base(insp.SourcePath))
	}
	if prof.Model != "" {
		prof.FieldSources["model"] = "filename:" + filepath.Base(insp.SourcePath)
	}
	if insp.Kind == "payload_bin" || insp.Kind == "payload_zip" {
		if insp.IsIncremental {
			prof.PayloadKind = "incremental"
		} else {
			prof.PayloadKind = "full"
		}
		prof.PayloadPartialUpdate = insp.PartialUpdate
		prof.PayloadReasons = append([]string(nil), insp.IncrementalReasons...)
		prof.FieldSources["payloadKind"] = fmt.Sprintf("payload.bin(minor=%d,partial=%v)", insp.MinorVersion, insp.PartialUpdate)
	}

	// Determine DynamicPartitions strictly from concrete evidence (super.img, payload dynamic metadata,
	// ro.boot.dynamic_partitions, or fstab logical flag) rather than guessing from partition names alone.
	if insp.Kind == "super_img" || insp.SuperBudgetBytes > 0 {
		prof.SuperPhysicalBytes = insp.SuperBudgetBytes
		prof.DynamicPartitions = true
		prof.FieldSources["dynamicPartitions"] = fmt.Sprintf("InspectInputSource(%s)", filepath.Base(insp.SourcePath))
	}

	// If source is an unpacked directory, extract deep metadata from props, super.img, boot/vendor_boot, fstab, and EROFS images.
	if st, sErr := os.Stat(insp.SourcePath); sErr == nil && st.IsDir() {
		enrichCompatProfileFromDir(ctx, insp.SourcePath, &prof)
	} else {
		// Single file: check if boot/vendor_boot/super/erofs directly.
		enrichCompatProfileFromFile(ctx, insp.SourcePath, &prof)
	}

	return prof, nil
}

func enrichCompatProfileFromDir(ctx context.Context, rootDir string, prof *CompatSourceProfile) {
	// 1. Scan build.prop files in deterministic order (later entries override earlier ones).
	type propFileSpec struct {
		rel  string
		rank int
	}
	var propFiles []propFileSpec
	_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(rootDir, p)
		if rErr != nil {
			return nil
		}
		depth := strings.Count(filepath.ToSlash(rel), "/")
		if d.IsDir() {
			if depth > 4 {
				return filepath.SkipDir
			}
			return nil
		}
		nameLower := strings.ToLower(d.Name())
		if nameLower == "build.prop" || nameLower == "default.prop" || nameLower == "prop.default" {
			propFiles = append(propFiles, propFileSpec{
				rel:  filepath.ToSlash(rel),
				rank: compatPropRank(filepath.ToSlash(rel)),
			})
		}
		return nil
	})
	sort.Slice(propFiles, func(i, j int) bool {
		if propFiles[i].rank != propFiles[j].rank {
			return propFiles[i].rank < propFiles[j].rank
		}
		return propFiles[i].rel < propFiles[j].rel
	})

	propVals := map[string]string{}
	propSrc := map[string]string{}
	for _, pf := range propFiles {
		raw, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(pf.rel)))
		if err != nil {
			continue
		}
		for lineNo, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			k, v, ok := strings.Cut(trimmed, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k == "" || v == "" {
				continue
			}
			propVals[k] = v
			propSrc[k] = fmt.Sprintf("%s:%d (%s)", pf.rel, lineNo+1, k)
		}
	}

	pickProp := func(field string, keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(propVals[k]); v != "" {
				prof.FieldSources[field] = propSrc[k]
				return v
			}
		}
		return ""
	}
	if v := pickProp("model", "ro.product.model", "ro.product.system.model", "ro.product.vendor.model", "ro.product.odm.model"); v != "" {
		prof.Model = v
	}
	if v := pickProp("device", "ro.product.device", "ro.product.system.device", "ro.product.vendor.device", "ro.product.odm.device"); v != "" {
		prof.Device = v
	}
	if v := pickProp("brand", "ro.product.brand", "ro.product.system.brand", "ro.product.vendor.brand"); v != "" {
		prof.Brand = v
	}
	if v := pickProp("manufacturer", "ro.product.manufacturer", "ro.product.system.manufacturer", "ro.product.vendor.manufacturer"); v != "" {
		prof.Manufacturer = v
	}
	if v := pickProp("androidRelease", "ro.build.version.release", "ro.system.build.version.release", "ro.vendor.build.version.release"); v != "" {
		prof.AndroidRelease = v
	}
	if v := pickProp("sdkVersion", "ro.build.version.sdk", "ro.system.build.version.sdk", "ro.vendor.build.version.sdk"); v != "" {
		if n, convErr := strconv.Atoi(v); convErr == nil {
			prof.SDKVersion = n
		}
	}
	if v := pickProp("incremental", "ro.build.version.incremental", "ro.system.build.version.incremental"); v != "" {
		prof.Incremental = v
	}
	if v := pickProp("securityPatch", "ro.build.version.security_patch", "ro.vendor.build.security_patch"); v != "" {
		prof.SecurityPatch = v
	}
	if v := pickProp("fingerprint", "ro.build.fingerprint", "ro.system.build.fingerprint", "ro.vendor.build.fingerprint"); v != "" {
		prof.Fingerprint = v
	}
	if v := pickProp("abType", "ro.build.ab_update"); v != "" {
		if strings.EqualFold(v, "true") || v == "1" {
			prof.ABType = "A/B"
		} else if strings.EqualFold(v, "false") || v == "0" {
			prof.ABType = "A-only"
		}
	}
	if v := pickProp("dynamicPartitions", "ro.boot.dynamic_partitions"); strings.EqualFold(v, "true") || v == "1" {
		prof.DynamicPartitions = true
	}

	// 2. Scan key images (super.img, boot.img, vendor_boot.img, erofs images) & fstab files.
	erofsSet := map[string]bool{}
	var fstabLocs []string
	fstabFmtSet := map[string]bool{}

	_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(rootDir, p)
		if rErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		depth := strings.Count(slashRel, "/")
		if d.IsDir() {
			if depth > 4 {
				return filepath.SkipDir
			}
			return nil
		}
		baseLower := strings.ToLower(d.Name())

		// Fstab detection
		if strings.HasPrefix(baseLower, "fstab.") {
			fstabLocs = append(fstabLocs, slashRel)
			if rawFstab, fErr := os.ReadFile(p); fErr == nil {
				for _, line := range strings.Split(string(rawFstab), "\n") {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" || strings.HasPrefix(trimmed, "#") {
						continue
					}
					fields := strings.Fields(trimmed)
					if len(fields) >= 3 {
						ft := strings.ToLower(fields[2])
						if ft == "ext4" || ft == "erofs" || ft == "f2fs" {
							fstabFmtSet[ft] = true
						}
					}
					if len(fields) >= 5 {
						for _, tok := range strings.Split(strings.ToLower(fields[4]), ",") {
							if strings.TrimSpace(tok) == "logical" {
								prof.DynamicPartitions = true
								if prof.FieldSources["dynamicPartitions"] == "" {
									prof.FieldSources["dynamicPartitions"] = slashRel + " (logical flag)"
								}
							}
						}
					}
				}
			}
		}

		// super.img group & budget inspection
		if strings.HasPrefix(baseLower, "super") && strings.HasSuffix(baseLower, ".img") && len(prof.SuperGroups) == 0 {
			inspectSuperCompat(ctx, p, slashRel, prof)
		}

		// boot.img / init_boot.img inspection (header version, kernel banner, GKI, AVB boot props)
		if (baseLower == "boot.img" || baseLower == "boot_a.img") && prof.BootHeaderVersion == 0 {
			inspectBootCompat(ctx, p, slashRel, prof)
		}

		// vendor_boot.img inspection
		if (baseLower == "vendor_boot.img" || baseLower == "vendor_boot_a.img") && prof.VendorBootVersion == 0 {
			inspectVendorBootCompat(p, slashRel, prof)
		}

		// EROFS partition image compression detection
		if strings.HasSuffix(baseLower, ".img") && depth <= 2 {
			if q, qErr := imgengine.InspectImage(p); qErr == nil && strings.EqualFold(q.Filesystem, "erofs") {
				if q.IsCompressed {
					erofsSet["erofs(compressed)"] = true
				} else {
					erofsSet["erofs(uncompressed)"] = true
				}
				if prof.ErofsAlgoSource == "" {
					prof.ErofsAlgoSource = slashRel
				}
			}
		}
		return nil
	})

	sort.Strings(fstabLocs)
	prof.FstabLocations = fstabLocs
	for ft := range fstabFmtSet {
		prof.FstabFormats = append(prof.FstabFormats, ft)
	}
	sort.Strings(prof.FstabFormats)

	for algo := range erofsSet {
		prof.ErofsAlgos = append(prof.ErofsAlgos, algo)
	}
	sort.Strings(prof.ErofsAlgos)
}

func inspectSuperCompat(ctx context.Context, imgPath, rel string, prof *CompatSourceProfile) {
	const lpPartAttrDisabled uint32 = 1 << 3
	sImg, lErr := superimage.Open(ctx, imgPath, 0)
	if lErr != nil {
		return
	}
	defer sImg.Close()

	lp := sImg.Layout
	prof.DynamicPartitions = true
	if prof.FieldSources["dynamicPartitions"] == "" {
		prof.FieldSources["dynamicPartitions"] = rel + " (lpdump)"
	}

	var usableBytes int64
	if len(lp.Devices) > 0 && lp.Devices[0].SizeBytes > lp.Devices[0].FirstSector*512 {
		usableBytes = int64(lp.Devices[0].SizeBytes - lp.Devices[0].FirstSector*512)
	} else if lp.LogicalBytes > 0 {
		usableBytes = lp.LogicalBytes
	}
	if usableBytes > 0 {
		prof.SuperPhysicalBytes = usableBytes
		prof.FieldSources["superPhysicalBytes"] = rel + " (lpdump usable)"
	}

	groupParts := map[string][]string{}
	groupUsed := map[string]int64{}
	for _, part := range lp.Partitions {
		// Exclude LP_PARTITION_ATTR_DISABLED Virtual A/B snapshot placeholders from active budget.
		if part.Attributes&lpPartAttrDisabled != 0 {
			continue
		}
		groupParts[part.Group] = append(groupParts[part.Group], part.Name)
		groupUsed[part.Group] += part.SizeBytes
	}
	for _, g := range lp.Groups {
		if g.Name == "default" && len(groupParts[g.Name]) == 0 {
			continue
		}
		parts := groupParts[g.Name]
		sort.Strings(parts)
		prof.SuperGroups = append(prof.SuperGroups, CompatSuperGroup{
			Name:       g.Name,
			MaxBytes:   int64(g.MaximumBytes),
			UsedBytes:  groupUsed[g.Name],
			Partitions: parts,
		})
	}
}

func enrichCompatProfileFromFile(ctx context.Context, filePath string, prof *CompatSourceProfile) {
	baseLower := strings.ToLower(filepath.Base(filePath))
	if strings.HasPrefix(baseLower, "super") && strings.HasSuffix(baseLower, ".img") {
		inspectSuperCompat(ctx, filePath, filepath.Base(filePath), prof)
	} else if strings.HasPrefix(baseLower, "boot") && strings.HasSuffix(baseLower, ".img") {
		inspectBootCompat(ctx, filePath, filepath.Base(filePath), prof)
	} else if strings.HasPrefix(baseLower, "vendor_boot") && strings.HasSuffix(baseLower, ".img") {
		inspectVendorBootCompat(filePath, filepath.Base(filePath), prof)
	} else if strings.HasSuffix(baseLower, ".img") {
		if q, err := imgengine.InspectImage(filePath); err == nil && strings.EqualFold(q.Filesystem, "erofs") {
			if q.IsCompressed {
				prof.ErofsAlgos = []string{"erofs(compressed)"}
			} else {
				prof.ErofsAlgos = []string{"erofs(uncompressed)"}
			}
			prof.ErofsAlgoSource = filepath.Base(filePath)
		}
	}
}

func inspectBootCompat(ctx context.Context, imgPath, rel string, prof *CompatSourceProfile) {
	if pb, err := bootimg.ParseFile(imgPath); err == nil {
		prof.BootHeaderVersion = pb.Info.HeaderVersion
		prof.FieldSources["bootHeaderVersion"] = rel
		banner := strings.TrimSpace(pb.Info.KernelBanner)
		if banner != "" && banner != "未读到" {
			prof.KernelVersion = banner
			if m := reLinuxVer.FindStringSubmatch(banner); len(m) == 2 {
				prof.KernelVersion = m[1]
			}
			prof.FieldSources["kernelVersion"] = rel + " (kernel banner)"
			if reGKIKern.MatchString(banner) {
				prof.IsGKI = true
				prof.FieldSources["isGki"] = rel + " (kernel banner)"
			}
		}
	}
	if avbInfo, err := avb.InspectImage(ctx, imgPath); err == nil && avbInfo.Footer != nil {
		bootProps := extractBootAVBProps(imgPath, int64(avbInfo.Footer.VBMetaOffset), int64(avbInfo.Footer.VBMetaBytes))
		if len(bootProps) > 0 {
			prof.BootAVBProps = bootProps
			prof.FieldSources["bootAvbProps"] = rel + " (AVB footer)"
		}
	}
}

var reAVBBootProp = regexp.MustCompile(`(com\.android\.build\.boot\.[a-zA-Z0-9_.-]+)\x00([^\x00]{1,128})\x00`)

func extractBootAVBProps(imgPath string, vbmetaOffset, vbmetaSize int64) map[string]string {
	f, err := os.Open(imgPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return nil
	}
	var readOff, readLen int64
	if vbmetaOffset >= 0 && vbmetaOffset < st.Size() && vbmetaSize > 0 {
		readOff = vbmetaOffset
		readLen = vbmetaSize
		if readLen > 256*1024 {
			readLen = 256 * 1024
		}
		if readOff+readLen > st.Size() {
			readLen = st.Size() - readOff
		}
	} else {
		readLen = 65536
		if st.Size() < readLen {
			readLen = st.Size()
		}
		readOff = st.Size() - readLen
	}
	if readLen <= 0 {
		return nil
	}
	buf := make([]byte, readLen)
	if _, err := f.ReadAt(buf, readOff); err != nil && err != io.EOF {
		return nil
	}
	matches := reAVBBootProp.FindAllSubmatch(buf, 16)
	if len(matches) == 0 {
		return nil
	}
	out := make(map[string]string, len(matches))
	for _, m := range matches {
		if len(m) == 3 {
			out[string(m[1])] = string(m[2])
		}
	}
	return out
}

func inspectVendorBootCompat(imgPath, rel string, prof *CompatSourceProfile) {
	if pv, err := bootimg.ParseVendorBootFile(imgPath); err == nil {
		vb := pv.Info
		prof.VendorBootVersion = vb.HeaderVersion
		prof.HasVendorRamdisk = vb.VendorRamdiskSize > 0
		prof.FieldSources["vendorBoot"] = fmt.Sprintf("%s (v%d, ramdisk=%d B)", rel, vb.HeaderVersion, vb.VendorRamdiskSize)
	}
}

func compatPropRank(rel string) int {
	lower := strings.ToLower(rel)
	switch {
	case strings.HasSuffix(lower, "default.prop") && !strings.Contains(lower, "/"):
		return 1
	case strings.HasPrefix(lower, "vendor/"):
		return 2
	case strings.HasPrefix(lower, "system/"):
		return 3
	case strings.HasPrefix(lower, "product/"):
		return 4
	case strings.HasPrefix(lower, "system_ext/"):
		return 5
	case strings.HasPrefix(lower, "odm/"):
		return 6
	default:
		return 7
	}
}

func evaluateCompatChecks(donor, base *CompatSourceProfile) []CompatCheckItem {
	var checks []CompatCheckItem

	// 1. Payload incremental check (both donor & base)
	for _, p := range []*CompatSourceProfile{donor, base} {
		if p == nil || p.PayloadKind == "none" {
			continue
		}
		roleCN := "供体"
		if p.Role == "base" {
			roleCN = "底包"
		}
		if p.PayloadKind == "incremental" {
			checks = append(checks, CompatCheckItem{
				ID:          "payload_type_" + p.Role,
				Category:    "payload",
				Title:       roleCN + " Payload 类型",
				Status:      "warn",
				Evidence:    fmt.Sprintf("incremental（%s）", strings.Join(p.PayloadReasons, "; ")),
				SourceField: p.FieldSources["payloadKind"],
				ActionHint:  "移植用包应为全量包（full OTA / fastboot tgz）",
			})
		} else {
			checks = append(checks, CompatCheckItem{
				ID:          "payload_type_" + p.Role,
				Category:    "payload",
				Title:       roleCN + " Payload 类型",
				Status:      "pass",
				Evidence:    "full（全量包）",
				SourceField: p.FieldSources["payloadKind"],
			})
		}
	}

	// 2. Dual-source checks when both donor and base exist
	if donor != nil && base != nil {
		// 2a. Android Release / SDK / Security Patch delta
		sdkStatus := "pass"
		if donor.SDKVersion > 0 && base.SDKVersion > 0 && donor.SDKVersion != base.SDKVersion {
			sdkStatus = "warn"
		}
		sdkDelta := "未知"
		if donor.SDKVersion > 0 && base.SDKVersion > 0 {
			sdkDelta = fmt.Sprintf("SDK %d vs %d（差值 %+d）", donor.SDKVersion, base.SDKVersion, donor.SDKVersion-base.SDKVersion)
		}
		patchDelta := fmt.Sprintf("安全补丁 %s vs %s", emptyDash(donor.SecurityPatch), emptyDash(base.SecurityPatch))
		checks = append(checks, CompatCheckItem{
			ID:          "android_sdk_delta",
			Category:    "version",
			Title:       "Android 主版本 / SDK / 安全补丁差值",
			Status:      sdkStatus,
			Evidence:    fmt.Sprintf("Android %s vs %s · %s · %s", emptyDash(donor.AndroidRelease), emptyDash(base.AndroidRelease), sdkDelta, patchDelta),
			SourceField: fmt.Sprintf("供体:%s | 底包:%s", emptyDash(donor.FieldSources["sdkVersion"]), emptyDash(base.FieldSources["sdkVersion"])),
		})

		// 2b. A/B slot consistency
		abStatus := "pass"
		abHint := ""
		if donor.ABType != "unknown" && base.ABType != "unknown" && donor.ABType != base.ABType {
			abStatus = "fail"
			abHint = "供体与底包 A/B 槽位架构不一致，需调整 fstab/slot 策略或更换匹配底包"
		} else if donor.ABType == "unknown" || base.ABType == "unknown" {
			abStatus = "warn"
		}
		checks = append(checks, CompatCheckItem{
			ID:          "ab_consistency",
			Category:    "layout",
			Title:       "A/B 槽位架构一致性",
			Status:      abStatus,
			Evidence:    fmt.Sprintf("供体=%s · 底包=%s", donor.ABType, base.ABType),
			SourceField: fmt.Sprintf("供体:%s | 底包:%s", emptyDash(donor.FieldSources["abType"]), emptyDash(base.FieldSources["abType"])),
			ActionHint:  abHint,
		})

		// 2c. Dynamic partitions consistency
		dynStatus := "pass"
		if donor.DynamicPartitions != base.DynamicPartitions {
			dynStatus = "fail"
		}
		checks = append(checks, CompatCheckItem{
			ID:          "dynamic_partitions",
			Category:    "layout",
			Title:       "动态分区 / Super 布局一致性",
			Status:      dynStatus,
			Evidence:    fmt.Sprintf("供体 dynamic=%v · 底包 dynamic=%v", donor.DynamicPartitions, base.DynamicPartitions),
			SourceField: fmt.Sprintf("供体:%s | 底包:%s", emptyDash(donor.FieldSources["dynamicPartitions"]), emptyDash(base.FieldSources["dynamicPartitions"])),
		})
	}

	// 3. Target super physical size & per-group budget check (prefer base, else donor)
	target := base
	if target == nil {
		target = donor
	}
	if target != nil && (target.SuperPhysicalBytes > 0 || len(target.SuperGroups) > 0) {
		var totalGroupUsed int64
		var groupDescs []string
		groupOverflow := false
		for _, g := range target.SuperGroups {
			totalGroupUsed += g.UsedBytes
			over := g.MaxBytes > 0 && g.UsedBytes > g.MaxBytes
			if over {
				groupOverflow = true
			}
			groupDescs = append(groupDescs, fmt.Sprintf("%s: %.1f/%.1f MiB (%d 分区)", g.Name, float64(g.UsedBytes)/(1024*1024), float64(g.MaxBytes)/(1024*1024), len(g.Partitions)))
		}
		status := "pass"
		hint := ""
		if groupOverflow || (target.SuperPhysicalBytes > 0 && totalGroupUsed > target.SuperPhysicalBytes) {
			status = "fail"
			hint = "逻辑分区总和超过 super group 或物理上限，需精简应用或改用更高压缩算法（如 erofs lz4hc）"
		}
		ev := fmt.Sprintf("super 物理 %.1f MiB", float64(target.SuperPhysicalBytes)/(1024*1024))
		if len(groupDescs) > 0 {
			ev += " · " + strings.Join(groupDescs, " ; ")
		}
		checks = append(checks, CompatCheckItem{
			ID:          "super_group_budget",
			Category:    "super",
			Title:       "目标 Super 物理容量与 Group 预算",
			Status:      status,
			Evidence:    ev,
			SourceField: target.FieldSources["superPhysicalBytes"],
			ActionHint:  hint,
		})
	}

	// 4. EROFS compression check
	var erofsAlgos []string
	var erofsSrc []string
	for _, p := range []*CompatSourceProfile{donor, base} {
		if p != nil && len(p.ErofsAlgos) > 0 {
			erofsAlgos = append(erofsAlgos, fmt.Sprintf("%s:[%s]", p.Role, strings.Join(p.ErofsAlgos, ",")))
			if p.ErofsAlgoSource != "" {
				erofsSrc = append(erofsSrc, p.ErofsAlgoSource)
			}
		}
	}
	if len(erofsAlgos) > 0 {
		checks = append(checks, CompatCheckItem{
			ID:          "erofs_compression",
			Category:    "filesystem",
			Title:       "EROFS 压缩算法检测",
			Status:      "pass",
			Evidence:    strings.Join(erofsAlgos, " | "),
			SourceField: strings.Join(erofsSrc, ", "),
			ActionHint:  "回打包 EROFS 时需在 mkfs.erofs 显式传入与目标内核匹配的 -z 算法",
		})
	}

	// 5. Boot / vendor_boot / fstab check
	if target != nil {
		bootEv := fmt.Sprintf(
			"boot_hdr=v%d · kernel=%s · GKI=%v · vendor_boot=v%d(ramdisk=%v) · fstab=%d(%s)",
			target.BootHeaderVersion,
			emptyDash(target.KernelVersion),
			target.IsGKI,
			target.VendorBootVersion,
			target.HasVendorRamdisk,
			len(target.FstabLocations),
			emptyDash(strings.Join(target.FstabFormats, ",")),
		)
		bootStatus := "pass"
		if target.BootHeaderVersion == 0 && target.VendorBootVersion == 0 && len(target.FstabLocations) == 0 {
			bootStatus = "warn"
		}
		checks = append(checks, CompatCheckItem{
			ID:          "boot_vendor_boot_fstab",
			Category:    "boot",
			Title:       "Boot / Vendor_Boot / Fstab 状态",
			Status:      bootStatus,
			Evidence:    bootEv,
			SourceField: strings.Join(target.FstabLocations, ", "),
		})
	}

	return checks
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func renderCompatPreflightMarkdown(r CompatPreflightReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 底包 / 供体兼容性预检报告\n\n")
	fmt.Fprintf(&b, "- 生成时间：`%s`\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- 汇总：`PASS %d` · `WARN %d` · `FAIL %d`\n\n", r.Summary.PassCount, r.Summary.WarnCount, r.Summary.FailCount)

	fmt.Fprintf(&b, "### 元信息对照\n\n")
	fmt.Fprintf(&b, "| 字段 | 供体 (Donor) | 底包 (Base) |\n| --- | --- | --- |\n")
	row := func(label, dv, bv string) {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", label, emptyDash(dv), emptyDash(bv))
	}
	valOr := func(p *CompatSourceProfile, fn func(*CompatSourceProfile) string) string {
		if p == nil {
			return "—"
		}
		return fn(p)
	}
	row("Model / Device", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.Model + " / " + p.Device }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.Model + " / " + p.Device }))
	row("Brand", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.Brand }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.Brand }))
	row("Android / SDK", valOr(r.Donor, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s (SDK %d)", p.AndroidRelease, p.SDKVersion) }), valOr(r.Base, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s (SDK %d)", p.AndroidRelease, p.SDKVersion) }))
	row("Incremental", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.Incremental }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.Incremental }))
	row("Security Patch", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.SecurityPatch }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.SecurityPatch }))
	row("Fingerprint", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.Fingerprint }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.Fingerprint }))
	row("Kernel / GKI", valOr(r.Donor, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s (GKI=%v)", emptyDash(p.KernelVersion), p.IsGKI) }), valOr(r.Base, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s (GKI=%v)", emptyDash(p.KernelVersion), p.IsGKI) }))
	row("A/B / Dynamic", valOr(r.Donor, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s / dynamic=%v", p.ABType, p.DynamicPartitions) }), valOr(r.Base, func(p *CompatSourceProfile) string { return fmt.Sprintf("%s / dynamic=%v", p.ABType, p.DynamicPartitions) }))
	row("Payload", valOr(r.Donor, func(p *CompatSourceProfile) string { return p.PayloadKind }), valOr(r.Base, func(p *CompatSourceProfile) string { return p.PayloadKind }))

	fmt.Fprintf(&b, "\n### 检查项\n\n")
	fmt.Fprintf(&b, "| 状态 | 检查项 | 依据值 | 来源字段 |\n| --- | --- | --- | --- |\n")
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", strings.ToUpper(c.Status), c.Title, c.Evidence, emptyDash(c.SourceField))
	}
	return b.String()
}
