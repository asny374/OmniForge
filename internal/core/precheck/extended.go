package precheck

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/sparse"
)

const (
	RuleP5 = "P5"
	RuleP6 = "P6"
	RuleP7 = "P7"
	RuleP8 = "P8"
)

// SamsungKnoxConfirmPhrase is the exact manual confirmation string required by Spec Section 6 (P7)
// before proceeding with Samsung firmware modifications that trip the irreversible Knox e-fuse.
const SamsungKnoxConfirmPhrase = "我已知晓Knox熔断风险"

const (
	CodeP5BigPClusterKernelOld   = "p5_big_pcluster_kernel_too_old"
	CodeP5CompressorKernelOld    = "p5_compressor_kernel_too_old"
	CodeP5KernelUnknown          = "p5_kernel_version_unknown"
	CodeP6RollbackDowngrade      = "p6_rollback_downgrade"
	CodeP6RollbackUpgrade        = "p6_rollback_upgrade"
	CodeP6DeviceUnchecked        = "p6_device_rollback_unchecked"
	CodeP6DeviceDowngrade        = "p6_device_rollback_downgrade"
	CodeP6MetadataMissing        = "p6_avb_metadata_missing"
	CodeP7BinaryDowngrade        = "p7_samsung_binary_downgrade"
	CodeP7BinaryUpgrade          = "p7_samsung_binary_upgrade"
	CodeP7BinaryUnreadable       = "p7_samsung_binary_unreadable"
	CodeP7KnoxUnconfirmed        = "p7_samsung_knox_unconfirmed"
	CodeP8OTATestKey             = "p8_ota_testkey_signature"
	CodeP8OTAUnsigned            = "p8_ota_unsigned"
	CodeP8OTACertUnreadable      = "p8_ota_cert_unreadable"
)

const (
	maxKernelScanBytes    = 128 << 20 // 128 MiB cap for boot/kernel image banner search
	maxGzipDecompressCap  = 64 << 20  // 64 MiB cap per embedded gzip stream
	maxOTACertEntryBytes  = 4 << 20   // 4 MiB cap per certificate/signature entry in OTA ZIP
	maxGzipCandidatesScan = 6
)

var (
	linuxBannerRe = regexp.MustCompile(`Linux version ([0-9]+)\.([0-9]+)(?:\.([0-9]+))?([^\x00\r\n]{0,120})`)
	kernelVerRe   = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?`)
	// Samsung PDA/Bootloader version pattern: <Model(4-7)><CSC/Region(2-3)><UpdateType U|S><Binary 0-9A-Z><OS/Year/Month/Rev(4 chars: e.g. EWH1, CXH7)>
	samsungVerRe = regexp.MustCompile(`(?i)(?:^|[_/\-\s])([A-Z][0-9]{3,4}[A-Z0-9]{0,2})([A-Z]{2,3})([US])([0-9A-Z])([A-Z]{2}[A-L][0-9A-Z])(?:$|[_.\-\s])`)
)

// Known AOSP testkey.x509.pem SHA-256 certificate fingerprints (lowercased hex).
var knownAOSPTestKeyCertSHA256 = map[string]bool{
	"a40da80a59d170caa950cf15c18c454d47a39b26989d8b640ecd745ba71bf5dc": true, // AOSP build/target/product/security/testkey.x509.pem
	"61ed377e85d386a8dfee6b864bd85b0bfaa5af81":                         true, // legacy reference guard
}

// KernelVersionInfo stores an extracted or parsed Linux kernel version.
type KernelVersionInfo struct {
	Found         bool   `json:"found"`
	VersionString string `json:"versionString"`
	Major         int    `json:"major,omitempty"`
	Minor         int    `json:"minor,omitempty"`
	Patch         int    `json:"patch,omitempty"`
	RawBanner     string `json:"rawBanner,omitempty"`
	Source        string `json:"source,omitempty"` // "image_raw" | "image_gzip" | "manual" | "none"
}

// P5Request configures EROFS compression / big pcluster compatibility verification.
type P5Request struct {
	Partition           string `json:"partition,omitempty"`
	Filesystem          string `json:"filesystem,omitempty"` // "erofs" | "ext4" | ...
	Compressor          string `json:"compressor,omitempty"` // e.g. "lz4hc,9", "lz4", "lzma", "deflate", "zstd", "none"
	PClusterBytes       uint32 `json:"pclusterBytes,omitempty"`
	BootImagePath       string `json:"bootImagePath,omitempty"`
	TargetKernelVersion string `json:"targetKernelVersion,omitempty"` // manual fallback if no boot image provided
}

// P5Details holds parsed evidence for P5.
type P5Details struct {
	Partition     string            `json:"partition,omitempty"`
	Filesystem    string            `json:"filesystem,omitempty"`
	Compressor    string            `json:"compressor,omitempty"`
	PClusterBytes uint32            `json:"pclusterBytes,omitempty"`
	Kernel        KernelVersionInfo `json:"kernel"`
}

// P6Request configures AVB ARB / rollback index verification.
type P6Request struct {
	BaselineImagePath  string  `json:"baselineImagePath,omitempty"`
	CandidateImagePath string  `json:"candidateImagePath,omitempty"`
	BaselineRollback   *uint64 `json:"baselineRollback,omitempty"`
	CandidateRollback  *uint64 `json:"candidateRollback,omitempty"`
	DeviceRollback     *uint64 `json:"deviceRollback,omitempty"` // nil => ADB read-only cannot read ("未检")
}

// P6Details holds parsed evidence for P6.
type P6Details struct {
	BaselineRollback  string `json:"baselineRollback"`            // numeric string or "未读到"
	CandidateRollback string `json:"candidateRollback"`           // numeric string or "未读到"
	DeviceRollback    string `json:"deviceRollback"`              // numeric string or "未检"
	DeviceStatus      string `json:"deviceStatus"`                // "unchecked" | "passed" | "blocked"
	BaselineLocation  string `json:"baselineLocation,omitempty"`  // rollback index location if read
	CandidateLocation string `json:"candidateLocation,omitempty"` // rollback index location if read
}

// SamsungVersionInfo describes a parsed Samsung firmware version and its Binary / SW REV bit.
type SamsungVersionInfo struct {
	Found       bool   `json:"found"`
	RawInput    string `json:"rawInput,omitempty"`
	VersionCode string `json:"versionCode,omitempty"`
	ModelPrefix string `json:"modelPrefix,omitempty"`
	RegionCode  string `json:"regionCode,omitempty"`
	UpdateType  string `json:"updateType,omitempty"` // "U" | "S"
	BinaryChar  string `json:"binaryChar,omitempty"` // "1"-"9", "A"-"Z"
	BinaryLevel int    `json:"binaryLevel,omitempty"`
}

// P7Request configures Samsung Binary bit comparison and Knox fuse confirmation.
type P7Request struct {
	Active           bool   `json:"active"`
	BaselineVersion  string `json:"baselineVersion,omitempty"`
	CandidateVersion string `json:"candidateVersion,omitempty"`
	KnoxConfirmation string `json:"knoxConfirmation,omitempty"`
}

// P7Details holds parsed evidence for P7.
type P7Details struct {
	Baseline      SamsungVersionInfo `json:"baseline"`
	Candidate     SamsungVersionInfo `json:"candidate"`
	KnoxConfirmed bool               `json:"knoxConfirmed"`
	RequiredText  string             `json:"requiredText"`
}

// OTACertInfo summarizes one X.509 certificate parsed from an OTA ZIP.
type OTACertInfo struct {
	Source    string `json:"source"`
	Subject   string `json:"subject"`
	Issuer    string `json:"issuer"`
	SHA256    string `json:"sha256"`
	IsTestKey bool   `json:"isTestKey"`
}

// P8Request configures OTA ZIP signature / testkey inspection.
type P8Request struct {
	ZipPath string `json:"zipPath,omitempty"`
}

// P8Details holds parsed evidence for P8.
type P8Details struct {
	ZipPath         string        `json:"zipPath,omitempty"`
	IsOTAZip        bool          `json:"isOtaZip"`
	OTAMarkers      []string      `json:"otaMarkers,omitempty"`
	TestKeyDetected bool          `json:"testKeyDetected"`
	Certificates    []OTACertInfo `json:"certificates,omitempty"`
}

// ExtendedRequest groups inputs and rule toggles for Spec Section 6 rules P5-P8.
type ExtendedRequest struct {
	EnableP5 bool       `json:"enableP5"`
	EnableP6 bool       `json:"enableP6"`
	EnableP7 bool       `json:"enableP7"`
	EnableP8 bool       `json:"enableP8"`
	P5       *P5Request `json:"p5,omitempty"`
	P6       *P6Request `json:"p6,omitempty"`
	P7       *P7Request `json:"p7,omitempty"`
	P8       *P8Request `json:"p8,omitempty"`
}

// ExtendedReport aggregates the P5-P8 rule reports and parsed evidence.
type ExtendedReport struct {
	CheckedAt         string       `json:"checkedAt"`
	Passed            bool         `json:"passed"`
	BlockingCount     int          `json:"blockingCount"`
	WarningCount      int          `json:"warningCount"`
	UncomparableCount int          `json:"uncomparableCount"`
	Rules             []RuleReport `json:"rules"`
	P5                *P5Details   `json:"p5,omitempty"`
	P6                *P6Details   `json:"p6,omitempty"`
	P7                *P7Details   `json:"p7,omitempty"`
	P8                *P8Details   `json:"p8,omitempty"`
}

// BlockingError returns an OF-4001 PrecheckError when any P5-P8 rule blocks export.
func (r ExtendedReport) BlockingError() error {
	if r.BlockingCount == 0 {
		return nil
	}
	firstRule := ""
	var reasons []string
	for _, rule := range r.Rules {
		if rule.BlockingCount == 0 {
			continue
		}
		if firstRule == "" {
			firstRule = rule.RuleID
		}
		for _, f := range rule.Findings {
			if f.Severity == SeverityBlocking {
				reasons = append(reasons, fmt.Sprintf("[%s] %s", rule.RuleID, f.Message))
			}
		}
	}
	return apperr.NewPrecheckError(
		firstRule,
		fmt.Sprintf("扩展预检（P5–P8）发现 %d 项拦截项，无法继续。", r.BlockingCount),
		strings.Join(reasons, " | "),
	)
}

// EvaluateExtended executes all enabled rules among P5, P6, P7, and P8.
func EvaluateExtended(ctx context.Context, req ExtendedRequest) (ExtendedReport, error) {
	report := ExtendedReport{
		CheckedAt: time.Now().Format(time.RFC3339),
		Rules:     make([]RuleReport, 0, 4),
	}

	// P5
	if !req.EnableP5 {
		report.Rules = append(report.Rules, disabledRuleReport(RuleP5, "EROFS 压缩与内核兼容性"))
	} else if req.P5 != nil {
		rule, details, err := CheckP5EROFSCompatibility(ctx, *req.P5)
		if err != nil {
			return ExtendedReport{}, err
		}
		report.Rules = append(report.Rules, rule)
		report.P5 = &details
	} else {
		report.Rules = append(report.Rules, passedRuleReport(RuleP5, "EROFS 压缩与内核兼容性"))
	}

	// P6
	if !req.EnableP6 {
		report.Rules = append(report.Rules, disabledRuleReport(RuleP6, "ARB / Rollback Index 检查"))
	} else if req.P6 != nil {
		rule, details, err := CheckP6ARBRollback(ctx, *req.P6)
		if err != nil {
			return ExtendedReport{}, err
		}
		report.Rules = append(report.Rules, rule)
		report.P6 = &details
	} else {
		report.Rules = append(report.Rules, passedRuleReport(RuleP6, "ARB / Rollback Index 检查"))
	}

	// P7
	if !req.EnableP7 {
		report.Rules = append(report.Rules, disabledRuleReport(RuleP7, "三星专项（Binary 位与 Knox 熔断确认）"))
	} else if req.P7 != nil && (req.P7.Active || strings.TrimSpace(req.P7.BaselineVersion) != "" || strings.TrimSpace(req.P7.CandidateVersion) != "") {
		rule, details := CheckP7Samsung(*req.P7)
		report.Rules = append(report.Rules, rule)
		report.P7 = &details
	} else {
		report.Rules = append(report.Rules, passedRuleReport(RuleP7, "三星专项（Binary 位与 Knox 熔断确认）"))
	}

	// P8
	if !req.EnableP8 {
		report.Rules = append(report.Rules, disabledRuleReport(RuleP8, "OTA ZIP 签名检查（testkey 警告）"))
	} else if req.P8 != nil && strings.TrimSpace(req.P8.ZipPath) != "" {
		rule, details, err := CheckP8OTASignature(ctx, *req.P8)
		if err != nil {
			return ExtendedReport{}, err
		}
		report.Rules = append(report.Rules, rule)
		report.P8 = &details
	} else {
		report.Rules = append(report.Rules, passedRuleReport(RuleP8, "OTA ZIP 签名检查（testkey 警告）"))
	}

	for _, rule := range report.Rules {
		report.BlockingCount += rule.BlockingCount
		report.WarningCount += rule.WarningCount
		report.UncomparableCount += rule.UncomparableCount
	}
	report.Passed = report.BlockingCount == 0
	return report, nil
}

// CheckP5EROFSCompatibility evaluates EROFS compression algorithm and big pcluster against
// the target Linux kernel version extracted from a boot/kernel image or manual input (Spec Section 6 & 11).
func CheckP5EROFSCompatibility(ctx context.Context, req P5Request) (RuleReport, P5Details, error) {
	rule := RuleReport{
		RuleID:   RuleP5,
		Name:     "EROFS 压缩与内核兼容性",
		Enabled:  true,
		Status:   RuleStatusPassed,
		Findings: make([]Finding, 0),
	}
	details := P5Details{
		Partition:     strings.TrimSpace(req.Partition),
		Filesystem:    strings.ToLower(strings.TrimSpace(req.Filesystem)),
		Compressor:    strings.TrimSpace(req.Compressor),
		PClusterBytes: req.PClusterBytes,
		Kernel: KernelVersionInfo{
			Found:         false,
			VersionString: "未读到",
			Source:        "none",
		},
	}

	if strings.TrimSpace(req.BootImagePath) != "" {
		kv, err := ExtractKernelVersionFromImage(ctx, req.BootImagePath)
		if err != nil {
			return RuleReport{}, P5Details{}, err
		}
		details.Kernel = kv
	} else if strings.TrimSpace(req.TargetKernelVersion) != "" {
		maj, min, patch, ok := ParseKernelVersion(req.TargetKernelVersion)
		if ok {
			details.Kernel = KernelVersionInfo{
				Found:         true,
				VersionString: formatKernelVersion(maj, min, patch),
				Major:         maj,
				Minor:         min,
				Patch:         patch,
				Source:        "manual",
			}
		}
	}

	// Non-EROFS filesystems are not subject to EROFS compression / big pcluster constraints.
	if details.Filesystem != "" && details.Filesystem != "erofs" {
		return rule, details, nil
	}

	compName := parseCompressorBase(details.Compressor)
	reqMaj, reqMin, compLabel := requiredKernelForCompressor(compName)
	needsBigPCluster := details.PClusterBytes > 4096

	// Check big pcluster (> 4096 requires Linux 5.13+ per Spec Section 11 #5).
	if needsBigPCluster {
		if !details.Kernel.Found {
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP5,
				RelPath:     "erofs/pcluster",
				DisplayPath: "EROFS big pcluster",
				NodeType:    "other",
				Category:    CategoryUncomparable,
				Severity:    SeverityWarning,
				Code:        CodeP5KernelUnknown,
				Message:     fmt.Sprintf("当前 EROFS 启用了 big pcluster（%d 字节，要求 Linux 内核 >= 5.13），但未能读取目标内核版本，请人工核对目标内核后再继续。", details.PClusterBytes),
			})
		} else if kernelLessThan(details.Kernel.Major, details.Kernel.Minor, 5, 13) {
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP5,
				RelPath:     "erofs/pcluster",
				DisplayPath: "EROFS big pcluster",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityWarning,
				Code:        CodeP5BigPClusterKernelOld,
				Message:     fmt.Sprintf("EROFS big pcluster（%d 字节）需要 Linux 内核 >= 5.13，但目标内核为 %s，低版本内核挂载将失败（警告，确认后可继续）。", details.PClusterBytes, details.Kernel.VersionString),
			})
		}
	}

	// Check compression algorithm minimum kernel version.
	if reqMaj > 0 {
		if !details.Kernel.Found {
			if reqMaj > 5 || (reqMaj == 5 && reqMin >= 16) {
				rule.Findings = append(rule.Findings, Finding{
					RuleID:      RuleP5,
					RelPath:     "erofs/compressor",
					DisplayPath: "EROFS 压缩算法",
					NodeType:    "other",
					Category:    CategoryUncomparable,
					Severity:    SeverityWarning,
					Code:        CodeP5KernelUnknown,
					Message:     fmt.Sprintf("当前 EROFS 使用 %s 压缩（要求 Linux 内核 >= %d.%d），但目标内核版本未读到，请核对目标内核支持情况。", compLabel, reqMaj, reqMin),
				})
			}
		} else if kernelLessThan(details.Kernel.Major, details.Kernel.Minor, reqMaj, reqMin) {
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP5,
				RelPath:     "erofs/compressor",
				DisplayPath: "EROFS 压缩算法",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityWarning,
				Code:        CodeP5CompressorKernelOld,
				Message:     fmt.Sprintf("EROFS 压缩模式 %s 需要 Linux 内核 >= %d.%d，但目标内核为 %s（警告，确认后可继续）。", compLabel, reqMaj, reqMin, details.Kernel.VersionString),
			})
		}
	}

	summarizeRule(&rule)
	return rule, details, nil
}

// CheckP6ARBRollback compares candidate AVB rollback index against the package baseline
// and (only when available) device rollback index. Per Spec Section 6, when device rollback
// cannot be read (typical for offline / non-root ADB), it MUST be explicitly marked unchecked ("未检").
func CheckP6ARBRollback(ctx context.Context, req P6Request) (RuleReport, P6Details, error) {
	rule := RuleReport{
		RuleID:   RuleP6,
		Name:     "ARB / Rollback Index 检查",
		Enabled:  true,
		Status:   RuleStatusPassed,
		Findings: make([]Finding, 0),
	}
	details := P6Details{
		BaselineRollback:  "未读到",
		CandidateRollback: "未读到",
		DeviceRollback:    "未检",
		DeviceStatus:      "unchecked",
	}

	var baseVal, candVal *uint64
	if req.BaselineRollback != nil {
		v := *req.BaselineRollback
		baseVal = &v
		details.BaselineRollback = strconv.FormatUint(v, 10)
	} else if strings.TrimSpace(req.BaselineImagePath) != "" {
		meta, err := readAVBMetaFast(ctx, req.BaselineImagePath)
		if err != nil {
			return RuleReport{}, P6Details{}, err
		}
		if meta != nil {
			v := meta.RollbackIndex
			baseVal = &v
			details.BaselineRollback = strconv.FormatUint(v, 10)
			details.BaselineLocation = strconv.FormatUint(uint64(meta.RollbackLocation), 10)
		} else {
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "avb/baseline",
				DisplayPath: filepath.Base(req.BaselineImagePath),
				NodeType:    "file",
				Category:    CategoryUncomparable,
				Severity:    SeverityWarning,
				Code:        CodeP6MetadataMissing,
				Message:     "原包基线镜像中未读到 AVB 元数据，无法提取包内 rollback index 基线。",
			})
		}
	}

	if req.CandidateRollback != nil {
		v := *req.CandidateRollback
		candVal = &v
		details.CandidateRollback = strconv.FormatUint(v, 10)
	} else if strings.TrimSpace(req.CandidateImagePath) != "" {
		meta, err := readAVBMetaFast(ctx, req.CandidateImagePath)
		if err != nil {
			return RuleReport{}, P6Details{}, err
		}
		if meta != nil {
			v := meta.RollbackIndex
			candVal = &v
			details.CandidateRollback = strconv.FormatUint(v, 10)
			details.CandidateLocation = strconv.FormatUint(uint64(meta.RollbackLocation), 10)
		} else {
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "avb/candidate",
				DisplayPath: filepath.Base(req.CandidateImagePath),
				NodeType:    "file",
				Category:    CategoryUncomparable,
				Severity:    SeverityWarning,
				Code:        CodeP6MetadataMissing,
				Message:     "新包镜像中未读到 AVB 元数据，无法核对 rollback index。",
			})
		}
	}

	if baseVal != nil && candVal != nil {
		switch {
		case *candVal < *baseVal:
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "avb/rollback_index",
				DisplayPath: "包内 Rollback Index 基线",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeP6RollbackDowngrade,
				Message:     fmt.Sprintf("新包 rollback index（%d）低于原包基线（%d），存在 ARB/回滚拦截风险，已拦截导出。", *candVal, *baseVal),
			})
		case *candVal > *baseVal:
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "avb/rollback_index",
				DisplayPath: "包内 Rollback Index 基线",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityWarning,
				Code:        CodeP6RollbackUpgrade,
				Message:     fmt.Sprintf("新包 rollback index（%d）高于原包基线（%d），刷入后可能抬高回滚位且无法降回旧版。", *candVal, *baseVal),
			})
		}
	}

	// Device current ARB / rollback value: MUST explicitly show unchecked when unavailable.
	if req.DeviceRollback == nil {
		details.DeviceRollback = "未检"
		details.DeviceStatus = "unchecked"
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP6,
			RelPath:     "device/rollback_index",
			DisplayPath: "设备当前 ARB / Rollback 值",
			NodeType:    "other",
			Category:    CategoryUncomparable,
			Severity:    SeverityWarning,
			Code:        CodeP6DeviceUnchecked,
			Message:     "设备当前 ARB/rollback 值未检（离线模式或 ADB 只读无法获取），不得假装设备侧已通过。",
		})
	} else {
		devVal := *req.DeviceRollback
		details.DeviceRollback = strconv.FormatUint(devVal, 10)
		if candVal == nil {
			details.DeviceStatus = "unchecked"
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "device/rollback_index",
				DisplayPath: "设备当前 ARB / Rollback 值",
				NodeType:    "other",
				Category:    CategoryUncomparable,
				Severity:    SeverityWarning,
				Code:        CodeP6DeviceUnchecked,
				Message:     fmt.Sprintf("新包 rollback index 未读到，无法与设备当前值（%d）完成防回滚比对。", devVal),
			})
		} else if *candVal < devVal {
			details.DeviceStatus = "blocked"
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP6,
				RelPath:     "device/rollback_index",
				DisplayPath: "设备当前 ARB / Rollback 值",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeP6DeviceDowngrade,
				Message:     fmt.Sprintf("新包 rollback index（%d）低于设备当前值（%d），刷入将被 ARB/AVB 拒绝或导致变砖，已拦截。", *candVal, devVal),
			})
		} else {
			details.DeviceStatus = "passed"
		}
	}

	summarizeRule(&rule)
	return rule, details, nil
}

// CheckP7Samsung compares Samsung Bootloader Binary / SW REV bits and enforces explicit
// manual confirmation of the irreversible Knox e-fuse warning (Spec Section 6).
func CheckP7Samsung(req P7Request) (RuleReport, P7Details) {
	rule := RuleReport{
		RuleID:   RuleP7,
		Name:     "三星专项（Binary 位与 Knox 熔断确认）",
		Enabled:  true,
		Status:   RuleStatusPassed,
		Findings: make([]Finding, 0),
	}

	baseInfo, baseOK := ParseSamsungBinaryVersion(req.BaselineVersion)
	candInfo, candOK := ParseSamsungBinaryVersion(req.CandidateVersion)
	confirmed := strings.TrimSpace(req.KnoxConfirmation) == SamsungKnoxConfirmPhrase

	details := P7Details{
		Baseline:      baseInfo,
		Candidate:     candInfo,
		KnoxConfirmed: confirmed,
		RequiredText:  SamsungKnoxConfirmPhrase,
	}

	if strings.TrimSpace(req.BaselineVersion) != "" && !baseOK {
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP7,
			RelPath:     "samsung/baseline_binary",
			DisplayPath: "三星原包 Binary 位",
			NodeType:    "other",
			Category:    CategoryUncomparable,
			Severity:    SeverityWarning,
			Code:        CodeP7BinaryUnreadable,
			Message:     fmt.Sprintf("未能从原包输入（%s）解析出三星标准版本号与 Binary 位（未读到）。", strings.TrimSpace(req.BaselineVersion)),
		})
	}
	if strings.TrimSpace(req.CandidateVersion) != "" && !candOK {
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP7,
			RelPath:     "samsung/candidate_binary",
			DisplayPath: "三星新包 Binary 位",
			NodeType:    "other",
			Category:    CategoryUncomparable,
			Severity:    SeverityWarning,
			Code:        CodeP7BinaryUnreadable,
			Message:     fmt.Sprintf("未能从新包输入（%s）解析出三星标准版本号与 Binary 位（未读到）。", strings.TrimSpace(req.CandidateVersion)),
		})
	}

	if baseOK && candOK {
		switch {
		case candInfo.BinaryLevel < baseInfo.BinaryLevel:
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP7,
				RelPath:     "samsung/binary_compare",
				DisplayPath: "三星 Binary / SW REV 对比",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeP7BinaryDowngrade,
				Message:     fmt.Sprintf("新包 Binary 位（%s / 等级 %d）低于原包基线（%s / 等级 %d），Odin 刷入必被 SW REV CHECK FAIL 拒绝，已拦截。", candInfo.BinaryChar, candInfo.BinaryLevel, baseInfo.BinaryChar, baseInfo.BinaryLevel),
			})
		case candInfo.BinaryLevel > baseInfo.BinaryLevel:
			rule.Findings = append(rule.Findings, Finding{
				RuleID:      RuleP7,
				RelPath:     "samsung/binary_compare",
				DisplayPath: "三星 Binary / SW REV 对比",
				NodeType:    "other",
				Category:    CategoryNewIssue,
				Severity:    SeverityWarning,
				Code:        CodeP7BinaryUpgrade,
				Message:     fmt.Sprintf("新包 Binary 位（%s / 等级 %d）高于原包基线（%s / 等级 %d），刷入后无法降回旧版 Binary。", candInfo.BinaryChar, candInfo.BinaryLevel, baseInfo.BinaryChar, baseInfo.BinaryLevel),
			})
		}
	}

	if !confirmed {
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP7,
			RelPath:     "samsung/knox_fuse",
			DisplayPath: "三星 Knox 熔断确认",
			NodeType:    "other",
			Category:    CategoryNewIssue,
			Severity:    SeverityBlocking,
			Code:        CodeP7KnoxUnconfirmed,
			Message:     fmt.Sprintf("修改三星固件或解锁 Bootloader 将永久熔断 Knox 物理位（0x1，不可逆）。请手动输入确认词「%s」后方可放行。", SamsungKnoxConfirmPhrase),
		})
	}

	summarizeRule(&rule)
	return rule, details
}

// CheckP8OTASignature inspects an Android OTA ZIP for signing certificates and warns when
// AOSP testkey is detected ("官方 recovery 不认", Spec Section 6).
func CheckP8OTASignature(ctx context.Context, req P8Request) (RuleReport, P8Details, error) {
	rule := RuleReport{
		RuleID:   RuleP8,
		Name:     "OTA ZIP 签名检查（testkey 警告）",
		Enabled:  true,
		Status:   RuleStatusPassed,
		Findings: make([]Finding, 0),
	}
	absZip, err := filepath.Abs(filepath.Clean(req.ZipPath))
	if err != nil {
		return RuleReport{}, P8Details{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 OTA ZIP 文件路径。", req.ZipPath, err)
	}
	zr, err := zip.OpenReader(absZip)
	if err != nil {
		return RuleReport{}, P8Details{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法以 ZIP 格式打开指定文件。", absZip, err)
	}
	defer zr.Close()

	details := P8Details{
		ZipPath:      absZip,
		OTAMarkers:   make([]string, 0),
		Certificates: make([]OTACertInfo, 0),
	}

	seenFingerprints := make(map[string]bool)
	var certEntries []*zip.File
	for _, f := range zr.File {
		select {
		case <-ctx.Done():
			return RuleReport{}, P8Details{}, apperr.Wrap(apperr.CodeTaskCancelled, "OTA 签名检查已取消。", absZip, ctx.Err())
		default:
		}
		norm := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		switch norm {
		case "META-INF/com/google/android/updater-script",
			"META-INF/com/google/android/update-binary",
			"payload.bin",
			"META-INF/com/android/otacert",
			"META-INF/com/android/metadata":
			details.IsOTAZip = true
			details.OTAMarkers = append(details.OTAMarkers, norm)
		}
		upper := strings.ToUpper(norm)
		if norm == "META-INF/com/android/otacert" ||
			(strings.HasPrefix(upper, "META-INF/") && !strings.Contains(norm[len("META-INF/"):], "/") &&
				(strings.HasSuffix(upper, ".RSA") || strings.HasSuffix(upper, ".EC") || strings.HasSuffix(upper, ".DSA"))) {
			certEntries = append(certEntries, f)
		}
	}

	if !details.IsOTAZip {
		return rule, details, nil
	}

	parseErrors := 0
	for _, entry := range certEntries {
		raw, err := readZipEntryBounded(entry, maxOTACertEntryBytes)
		if err != nil {
			parseErrors++
			continue
		}
		certs := extractCertificates(raw)
		if len(certs) == 0 {
			parseErrors++
			continue
		}
		for _, cert := range certs {
			sum := sha256.Sum256(cert.Raw)
			fp := hex.EncodeToString(sum[:])
			if seenFingerprints[fp] {
				continue
			}
			seenFingerprints[fp] = true
			isTest := isKnownTestKeyCert(cert, fp)
			if isTest {
				details.TestKeyDetected = true
			}
			details.Certificates = append(details.Certificates, OTACertInfo{
				Source:    entry.Name,
				Subject:   cert.Subject.String(),
				Issuer:    cert.Issuer.String(),
				SHA256:    fp,
				IsTestKey: isTest,
			})
		}
	}

	if details.TestKeyDetected {
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP8,
			RelPath:     "META-INF/otacert",
			DisplayPath: filepath.Base(absZip),
			NodeType:    "file",
			Category:    CategoryNewIssue,
			Severity:    SeverityWarning,
			Code:        CodeP8OTATestKey,
			Message:     "OTA ZIP 签名密钥为 AOSP testkey，官方 Recovery 不认（仅第三方 Recovery 或自定义信任公钥环境可刷；警告，确认后可继续）。",
		})
	} else if len(details.Certificates) == 0 {
		code := CodeP8OTAUnsigned
		msg := "未在 OTA ZIP 中检测到签名证书（未签名包），官方 Recovery 不认（警告，确认后可继续）。"
		if parseErrors > 0 {
			code = CodeP8OTACertUnreadable
			msg = "OTA ZIP 存在签名条目但未能解析出有效 X.509 证书，无法确认签名身份（官方 Recovery 可能拒绝）。"
		}
		rule.Findings = append(rule.Findings, Finding{
			RuleID:      RuleP8,
			RelPath:     "META-INF/CERT.RSA",
			DisplayPath: filepath.Base(absZip),
			NodeType:    "file",
			Category:    CategoryNewIssue,
			Severity:    SeverityWarning,
			Code:        code,
			Message:     msg,
		})
	}

	summarizeRule(&rule)
	return rule, details, nil
}

// ExtractKernelVersionFromImage scans a boot/kernel image (raw or containing embedded gzip
// kernel payloads) for a real Linux version banner. Returns Found=false ("未读到") when absent.
func ExtractKernelVersionFromImage(ctx context.Context, imagePath string) (KernelVersionInfo, error) {
	abs, err := filepath.Abs(filepath.Clean(imagePath))
	if err != nil {
		return KernelVersionInfo{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析内核/boot 镜像路径。", imagePath, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		return KernelVersionInfo{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开指定的内核/boot 镜像。", abs, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return KernelVersionInfo{}, err
	}
	if !info.Mode().IsRegular() {
		return KernelVersionInfo{}, apperr.New(apperr.CodeInvalidPath, "内核/boot 镜像必须是普通文件。", abs)
	}
	readLimit := info.Size()
	if readLimit > maxKernelScanBytes {
		readLimit = maxKernelScanBytes
	}

	// Stream scan in 1 MiB chunks with 256-byte overlap for raw uncompressed Linux banner,
	// while recording candidate gzip stream offsets (\x1f\x8b\x08) for fallback inspection.
	const chunkSize = 1 << 20
	const overlap = 256
	buf := make([]byte, chunkSize+overlap)
	var offset int64
	tailLen := 0
	gzipOffsets := make([]int64, 0, maxGzipCandidatesScan)

	for offset < readLimit {
		select {
		case <-ctx.Done():
			return KernelVersionInfo{}, apperr.Wrap(apperr.CodeTaskCancelled, "内核版本读取已取消。", abs, ctx.Err())
		default:
		}
		toRead := int64(chunkSize)
		if readLimit-offset < toRead {
			toRead = readLimit - offset
		}
		n, rErr := f.ReadAt(buf[tailLen:tailLen+int(toRead)], offset)
		if n > 0 {
			window := buf[:tailLen+n]
			if kv, ok := matchLinuxBanner(window, "image_raw"); ok {
				return kv, nil
			}
			// Record gzip magic candidates inside the new portion.
			if len(gzipOffsets) < maxGzipCandidatesScan {
				search := window
				basePos := offset - int64(tailLen)
				pos := 0
				for len(gzipOffsets) < maxGzipCandidatesScan {
					idx := bytes.Index(search[pos:], []byte{0x1f, 0x8b, 0x08})
					if idx < 0 {
						break
					}
					candOff := basePos + int64(pos+idx)
					if candOff >= 0 && (len(gzipOffsets) == 0 || gzipOffsets[len(gzipOffsets)-1] != candOff) {
						gzipOffsets = append(gzipOffsets, candOff)
					}
					pos += idx + 3
				}
			}
			if len(window) >= overlap {
				copy(buf[:overlap], window[len(window)-overlap:])
				tailLen = overlap
			} else {
				copy(buf[:len(window)], window)
				tailLen = len(window)
			}
			offset += int64(n)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return KernelVersionInfo{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取内核/boot 镜像失败。", abs, rErr)
		}
	}

	// Fallback: inspect candidate embedded gzip streams (bounded to maxGzipDecompressCap).
	for _, gzOff := range gzipOffsets {
		select {
		case <-ctx.Done():
			return KernelVersionInfo{}, apperr.Wrap(apperr.CodeTaskCancelled, "内核版本读取已取消。", abs, ctx.Err())
		default:
		}
		sr := io.NewSectionReader(f, gzOff, info.Size()-gzOff)
		gzr, err := gzip.NewReader(sr)
		if err != nil {
			continue
		}
		kv, found := scanStreamForBanner(ctx, io.LimitReader(gzr, maxGzipDecompressCap), "image_gzip")
		_ = gzr.Close()
		if found {
			return kv, nil
		}
	}

	return KernelVersionInfo{
		Found:         false,
		VersionString: "未读到",
		Source:        "none",
	}, nil
}

// ParseKernelVersion parses a major.minor[.patch] version string (e.g. "5.10.168").
func ParseKernelVersion(raw string) (major, minor, patch int, ok bool) {
	m := kernelVerRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0, 0, 0, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, 0, false
	}
	pat := 0
	if m[3] != "" {
		pat, _ = strconv.Atoi(m[3])
	}
	return maj, min, pat, true
}

// ParseSamsungBinaryVersion parses Samsung PDA/BL/AP/CP/CSC version strings or filenames
// and extracts the official Bootloader Binary / SW REV bit (1-9 => 1..9, A-Z => 10..35).
func ParseSamsungBinaryVersion(input string) (SamsungVersionInfo, bool) {
	trimmed := strings.TrimSpace(input)
	out := SamsungVersionInfo{RawInput: trimmed}
	if trimmed == "" {
		return out, false
	}
	m := samsungVerRe.FindStringSubmatch(trimmed)
	if m == nil {
		return out, false
	}
	binChar := strings.ToUpper(m[4])
	level, ok := decodeSamsungBinaryChar(binChar[0])
	if !ok {
		return out, false
	}
	out.Found = true
	out.ModelPrefix = strings.ToUpper(m[1])
	out.RegionCode = strings.ToUpper(m[2])
	out.UpdateType = strings.ToUpper(m[3])
	out.BinaryChar = binChar
	out.BinaryLevel = level
	out.VersionCode = out.ModelPrefix + out.RegionCode + out.UpdateType + out.BinaryChar + strings.ToUpper(m[5])
	return out, true
}

func decodeSamsungBinaryChar(ch byte) (int, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0'), true
	case ch >= 'A' && ch <= 'Z':
		return int(ch-'A') + 10, true
	default:
		return 0, false
	}
}

func scanStreamForBanner(ctx context.Context, r io.Reader, source string) (KernelVersionInfo, bool) {
	const chunkSize = 256 << 10
	const overlap = 256
	buf := make([]byte, chunkSize+overlap)
	tail := 0
	for {
		select {
		case <-ctx.Done():
			return KernelVersionInfo{}, false
		default:
		}
		n, err := r.Read(buf[tail : tail+chunkSize])
		if n > 0 {
			window := buf[:tail+n]
			if kv, ok := matchLinuxBanner(window, source); ok {
				return kv, true
			}
			if len(window) >= overlap {
				copy(buf[:overlap], window[len(window)-overlap:])
				tail = overlap
			} else {
				copy(buf[:len(window)], window)
				tail = len(window)
			}
		}
		if err != nil {
			return KernelVersionInfo{}, false
		}
	}
}

func matchLinuxBanner(data []byte, source string) (KernelVersionInfo, bool) {
	m := linuxBannerRe.FindSubmatch(data)
	if m == nil {
		return KernelVersionInfo{}, false
	}
	maj, err1 := strconv.Atoi(string(m[1]))
	min, err2 := strconv.Atoi(string(m[2]))
	if err1 != nil || err2 != nil {
		return KernelVersionInfo{}, false
	}
	pat := 0
	if len(m[3]) > 0 {
		pat, _ = strconv.Atoi(string(m[3]))
	}
	return KernelVersionInfo{
		Found:         true,
		VersionString: formatKernelVersion(maj, min, pat),
		Major:         maj,
		Minor:         min,
		Patch:         pat,
		RawBanner:     strings.TrimSpace(string(m[0])),
		Source:        source,
	}, true
}

func formatKernelVersion(maj, min, pat int) string {
	if pat > 0 {
		return fmt.Sprintf("%d.%d.%d", maj, min, pat)
	}
	return fmt.Sprintf("%d.%d", maj, min)
}

func kernelLessThan(maj, min, reqMaj, reqMin int) bool {
	if maj != reqMaj {
		return maj < reqMaj
	}
	return min < reqMin
}

func parseCompressorBase(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "none" || s == "uncompressed" {
		return "none"
	}
	if idx := strings.IndexAny(s, ",: "); idx > 0 {
		s = s[:idx]
	}
	return s
}

func requiredKernelForCompressor(base string) (maj, min int, label string) {
	switch base {
	case "", "none":
		return 0, 0, "none"
	case "lz4", "lz4hc":
		return 4, 19, base
	case "lzma", "microlzma":
		return 5, 16, "lzma"
	case "deflate":
		return 6, 6, "deflate"
	case "zstd":
		return 6, 10, "zstd"
	default:
		return 0, 0, base
	}
}

func readAVBMetaFast(ctx context.Context, imagePath string) (*avb.Metadata, error) {
	abs, err := filepath.Abs(filepath.Clean(imagePath))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 AVB 镜像路径。", imagePath, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 AVB 镜像文件。", abs, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, apperr.New(apperr.CodeInvalidPath, "AVB 检查目标必须是普通文件。", abs)
	}
	sr, err := sparse.OpenReaderAt(ctx, f, info.Size())
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法解析 Android Sparse 镜像。", abs, err)
	}
	var logical io.ReaderAt = f
	logicalSize := info.Size()
	if sr != nil {
		logical = sr
		logicalSize = sr.Size()
	}
	insp, err := avb.ReadImageMetadata(logical, logicalSize)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取镜像 AVB 元数据失败。", abs, err)
	}
	return insp.Metadata, nil
}

func readZipEntryBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("zip entry %s exceeds %d bytes", f.Name, limit)
	}
	return data, nil
}

// extractCertificates parses raw PEM X.509, raw DER X.509, or DER PKCS#7 SignedData
// structures (such as Android META-INF/CERT.RSA) using pure Go standard library crypto/x509 + encoding/asn1.
func extractCertificates(raw []byte) []*x509.Certificate {
	var out []*x509.Certificate

	// 1. Try PEM block(s) (standard META-INF/com/android/otacert format).
	rest := raw
	for len(rest) > 0 {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
			out = append(out, cert)
		}
		rest = next
	}
	if len(out) > 0 {
		return out
	}

	// 2. Try single DER X.509 certificate.
	if cert, err := x509.ParseCertificate(raw); err == nil {
		return []*x509.Certificate{cert}
	}

	// 3. Try DER PKCS#7 ContentInfo -> SignedData -> context-specific [0] certificates.
	type contentInfo struct {
		ContentType asn1.ObjectIdentifier
		Content     asn1.RawValue `asn1:"explicit,optional,tag:0"`
	}
	type signedData struct {
		Version          int
		DigestAlgorithms asn1.RawValue
		EncapContentInfo asn1.RawValue
		Certificates     asn1.RawValue `asn1:"optional,tag:0"`
	}
	var ci contentInfo
	if _, err := asn1.Unmarshal(raw, &ci); err != nil {
		return nil
	}
	var sd signedData
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil || len(sd.Certificates.Bytes) == 0 {
		return nil
	}
	certBytes := sd.Certificates.Bytes
	for len(certBytes) > 0 {
		var rawCert asn1.RawValue
		next, err := asn1.Unmarshal(certBytes, &rawCert)
		if err != nil {
			break
		}
		if cert, err := x509.ParseCertificate(rawCert.FullBytes); err == nil {
			out = append(out, cert)
		}
		certBytes = next
	}
	return out
}

func isKnownTestKeyCert(cert *x509.Certificate, sha256Hex string) bool {
	if knownAOSPTestKeyCertSHA256[strings.ToLower(sha256Hex)] {
		return true
	}
	subj := strings.ToLower(cert.Subject.String())
	if strings.Contains(subj, "testkey") || strings.Contains(subj, "test-key") {
		return true
	}
	// Canonical AOSP testkey.x509.pem DN:
	// C=US, ST=California, L=Mountain View, O=Android, OU=Android, CN=Android, emailAddress=android@android.com
	isAOSPAndroidDN := strings.EqualFold(cert.Subject.CommonName, "Android") &&
		len(cert.Subject.Organization) > 0 && strings.EqualFold(cert.Subject.Organization[0], "Android") &&
		len(cert.Subject.OrganizationalUnit) > 0 && strings.EqualFold(cert.Subject.OrganizationalUnit[0], "Android")
	if isAOSPAndroidDN {
		if strings.Contains(subj, "android@android.com") {
			return true
		}
		for _, em := range cert.EmailAddresses {
			if strings.EqualFold(em, "android@android.com") {
				return true
			}
		}
		for _, attr := range cert.Subject.Names {
			if s, ok := attr.Value.(string); ok && strings.EqualFold(s, "android@android.com") {
				return true
			}
		}
	}
	return false
}

func disabledRuleReport(id, name string) RuleReport {
	return RuleReport{
		RuleID:   id,
		Name:     name,
		Enabled:  false,
		Status:   RuleStatusDisabled,
		Findings: make([]Finding, 0),
	}
}

func passedRuleReport(id, name string) RuleReport {
	return RuleReport{
		RuleID:   id,
		Name:     name,
		Enabled:  true,
		Status:   RuleStatusPassed,
		Findings: make([]Finding, 0),
	}
}

func summarizeRule(rule *RuleReport) {
	for _, f := range rule.Findings {
		if f.Severity == SeverityBlocking {
			rule.BlockingCount++
		} else {
			rule.WarningCount++
		}
		if f.Category == CategoryUncomparable {
			rule.UncomparableCount++
		}
	}
	switch {
	case rule.BlockingCount > 0:
		rule.Status = RuleStatusBlocked
	case rule.WarningCount > 0:
		rule.Status = RuleStatusWarning
	default:
		rule.Status = RuleStatusPassed
	}
}
