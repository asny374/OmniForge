package porting

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
)

// PartitionSpec describes one discovered partition in a donor, base, or GSI source.
type PartitionSpec struct {
	Name        string `json:"name"`
	SizeBytes   int64  `json:"sizeBytes"`
	Filesystem  string `json:"filesystem,omitempty"`
	InSuper     bool   `json:"inSuper"`
	WorkTreeDir string `json:"workTreeDir,omitempty"`
	ImagePath   string `json:"imagePath,omitempty"`
}

// InputInspection summarizes a firmware package, image, or unpacked project directory.
type InputInspection struct {
	SourcePath       string          `json:"sourcePath"`
	Kind             string          `json:"kind"` // directory | fastboot_tgz | payload_zip | payload_bin | sdat_zip | super_img | partition_img | external_file
	PackageName      string          `json:"packageName"`
	Model            string          `json:"model,omitempty"`
	Version          string          `json:"version,omitempty"`
	Region           string          `json:"region,omitempty"`
	SystemFamily     string          `json:"systemFamily,omitempty"`
	Arch             string          `json:"arch,omitempty"`
	ABType           string          `json:"abType,omitempty"`
	AndroidVersion   string          `json:"androidVersion,omitempty"`
	Filesystem       string          `json:"filesystem,omitempty"`
	TotalBytes       int64           `json:"totalBytes,omitempty"`
	SuperBudgetBytes int64           `json:"superBudgetBytes,omitempty"`
	PartitionCount     int             `json:"partitionCount"`
	Partitions         []PartitionSpec `json:"partitions"`
	UnpackedRoot       string          `json:"unpackedRoot,omitempty"`
	IsIncremental      bool            `json:"isIncremental,omitempty"`
	MinorVersion       uint32          `json:"minorVersion,omitempty"`
	PartialUpdate      bool            `json:"partialUpdate,omitempty"`
	IncrementalReasons []string        `json:"incrementalReasons,omitempty"`
	IncrementalNotice  string          `json:"incrementalNotice,omitempty"`
}

// PartitionDecisionRow represents one partition row in the dual-column partition selector.
type PartitionDecisionRow struct {
	Name           string `json:"name"`
	InSuper        bool   `json:"inSuper"`
	DonorSizeBytes int64  `json:"donorSizeBytes,omitempty"`
	DonorFS        string `json:"donorFs,omitempty"`
	BaseSizeBytes  int64  `json:"baseSizeBytes,omitempty"`
	BaseFS         string `json:"baseFs,omitempty"`
	Action         string `json:"action"` // donor | base | merge | drop
	EstimatedBytes int64  `json:"estimatedBytes"`
}

// PartitionDecisionPlan is the computed dual-column comparison and super budget tally.
type PartitionDecisionPlan struct {
	PortType         PortType               `json:"portType"`
	SuperBudgetBytes int64                  `json:"superBudgetBytes"`
	SuperUsedBytes   int64                  `json:"superUsedBytes"`
	OverBudget       bool                   `json:"overBudget"`
	Rows             []PartitionDecisionRow `json:"rows"`
}

// PropDiffItem represents one property key comparison between donor and base worktrees.
type PropDiffItem struct {
	Group           string `json:"group"` // e.g. system/build.prop, vendor/build.prop
	Key             string `json:"key"`
	DonorValue      string `json:"donorValue,omitempty"`
	BaseValue       string `json:"baseValue,omitempty"`
	Kind            string `json:"kind"`            // conflict | donor_only | base_only
	SuggestedChoice string `json:"suggestedChoice"` // donor | base
	Choice          string `json:"choice"`          // donor | base | custom | delete
	CustomValue     string `json:"customValue,omitempty"`
}

// PropMergeReport summarizes all scanned prop files and key diffs between donor and base.
type PropMergeReport struct {
	DonorRoot     string         `json:"donorRoot"`
	BaseRoot      string         `json:"baseRoot"`
	Groups        []string       `json:"groups"`
	TotalKeys     int            `json:"totalKeys"`
	ConflictCount int            `json:"conflictCount"`
	DonorOnly     int            `json:"donorOnly"`
	BaseOnly      int            `json:"baseOnly"`
	Items         []PropDiffItem `json:"items"`
}

// FeatureDiffItem represents one XML feature/config difference between donor and base.
type FeatureDiffItem struct {
	Category   string `json:"category"` // permissions | device_features | sysconfig
	File       string `json:"file"`
	Name       string `json:"name"`
	DonorValue string `json:"donorValue,omitempty"`
	BaseValue  string `json:"baseValue,omitempty"`
	Kind       string `json:"kind"`   // conflict | donor_only | base_only
	Choice     string `json:"choice"` // donor | base | disable
}

// FeatureDiffReport summarizes XML feature differences between donor and base trees.
type FeatureDiffReport struct {
	DonorRoot     string            `json:"donorRoot"`
	BaseRoot      string            `json:"baseRoot"`
	TotalItems    int               `json:"totalItems"`
	ConflictCount int               `json:"conflictCount"`
	Items         []FeatureDiffItem `json:"items"`
}

var dynamicSuperPartitions = map[string]bool{
	"system": true, "system_ext": true, "product": true, "vendor": true, "odm": true,
	"mi_ext": true, "vendor_dlkm": true, "odm_dlkm": true, "system_dlkm": true,
	"my_product": true, "my_stock": true, "my_heytap": true, "my_region": true,
	"my_carrier": true, "my_bigball": true, "my_manifest": true, "my_engineering": true,
	"my_company": true, "my_preload": true, "opproduct": true, "cust": true, "odm_ext": true,
}

var donorDefaultPartitions = map[string]bool{
	"system": true, "system_ext": true, "product": true, "mi_ext": true,
	"my_product": true, "my_stock": true, "my_heytap": true, "my_region": true,
	"my_carrier": true, "my_bigball": true, "my_manifest": true, "my_preload": true,
	"opproduct": true, "cust": true,
}

func normalizePartName(raw string) string {
	n := strings.ToLower(strings.TrimSpace(raw))
	n = strings.TrimSuffix(n, ".img")
	n = strings.TrimSuffix(n, ".new.dat.br")
	n = strings.TrimSuffix(n, ".new.dat")
	n = strings.TrimSuffix(n, "_a")
	n = strings.TrimSuffix(n, "_b")
	return n
}

func isDynamicPartition(name string) bool {
	return dynamicSuperPartitions[normalizePartName(name)]
}

// InspectInputSource inspects a firmware archive, super/partition image, or unpacked directory
// strictly read-only and returns normalized metadata and partition inventory.
func InspectInputSource(ctx context.Context, sourcePath, role string) (InputInspection, error) {
	cleaned := filepath.Clean(strings.TrimSpace(sourcePath))
	if cleaned == "" || cleaned == "." {
		return InputInspection{}, apperr.New(apperr.CodeInvalidPath, "输入路径不能为空。", sourcePath)
	}
	st, err := os.Stat(cleaned)
	if err != nil {
		return InputInspection{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的输入文件或目录。", cleaned, err)
	}

	baseName := filepath.Base(cleaned)
	meta := rommeta.Inspect(baseName)
	out := InputInspection{
		SourcePath:   cleaned,
		PackageName:  baseName,
		Model:        meta.ModelCode,
		Version:      meta.Version,
		Region:       meta.RegionCode,
		SystemFamily: meta.SystemFamily,
		Partitions:   []PartitionSpec{},
	}
	if meta.ModelName != "" && out.Model != "" {
		out.Model = fmt.Sprintf("%s (%s)", meta.ModelCode, meta.ModelName)
	}

	if st.IsDir() {
		out.Kind = "directory"
		out.UnpackedRoot = cleaned
		inspectDirectorySource(cleaned, &out)
		out.PartitionCount = len(out.Partitions)
		return out, nil
	}

	out.TotalBytes = st.Size()
	lower := strings.ToLower(baseName)

	// 1. Fastboot .tgz / .tar.gz
	if strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") {
		out.Kind = "fastboot_tgz"
		prev, pErr := fastboot.Inspect(ctx, cleaned, nil)
		if pErr == nil {
			for _, img := range prev.Images {
				pn := normalizePartName(img.Name)
				if pn == "super" {
					if img.Bytes > out.SuperBudgetBytes {
						out.SuperBudgetBytes = img.Bytes
					}
					continue
				}
				out.Partitions = append(out.Partitions, PartitionSpec{
					Name:       pn,
					SizeBytes:  img.Bytes,
					Filesystem: img.Filesystem,
					InSuper:    isDynamicPartition(pn),
				})
			}
			out.PartitionCount = len(out.Partitions)
			return out, nil
		}
	}

	// 2. payload.bin or OTA zip containing payload.bin / sdat
	if lower == "payload.bin" || strings.HasSuffix(lower, ".bin") {
		if insp, pErr := payload.Inspect(ctx, cleaned); pErr == nil && insp != nil {
			out.Kind = "payload_bin"
			populateFromPayload(insp, &out)
			return out, nil
		}
	}
	if strings.HasSuffix(lower, ".zip") {
		if insp, pErr := payload.Inspect(ctx, cleaned); pErr == nil && insp != nil {
			out.Kind = "payload_zip"
			populateFromPayload(insp, &out)
			return out, nil
		}
		if zr, zErr := zip.OpenReader(cleaned); zErr == nil {
			defer zr.Close()
			seen := make(map[string]bool)
			hasTransferList := false
			for _, zf := range zr.File {
				bn := strings.ToLower(path.Base(zf.Name))
				if strings.HasSuffix(bn, ".transfer.list") {
					hasTransferList = true
					pn := normalizePartName(strings.TrimSuffix(bn, ".transfer.list"))
					if !seen[pn] {
						seen[pn] = true
						out.Partitions = append(out.Partitions, PartitionSpec{
							Name:       pn,
							SizeBytes:  int64(zf.UncompressedSize64),
							Filesystem: "sdat",
							InSuper:    isDynamicPartition(pn),
						})
					}
				} else if strings.HasSuffix(bn, ".img") {
					pn := normalizePartName(bn)
					if !seen[pn] {
						seen[pn] = true
						out.Partitions = append(out.Partitions, PartitionSpec{
							Name:      pn,
							SizeBytes: int64(zf.UncompressedSize64),
							InSuper:   isDynamicPartition(pn),
						})
					}
				}
			}
			if len(out.Partitions) > 0 {
				if hasTransferList {
					out.Kind = "sdat_zip"
				} else {
					out.Kind = "fastboot_zip"
				}
				sort.Slice(out.Partitions, func(i, j int) bool { return out.Partitions[i].Name < out.Partitions[j].Name })
				out.PartitionCount = len(out.Partitions)
				return out, nil
			}
		}
	}

	// 3. super.img (raw or sparse)
	if strings.HasPrefix(lower, "super") && strings.HasSuffix(lower, ".img") {
		if sImg, sErr := superimage.Open(ctx, cleaned, 0); sErr == nil {
			defer sImg.Close()
			out.Kind = "super_img"
			out.SuperBudgetBytes = sImg.Layout.LogicalBytes
			for _, p := range sImg.Layout.Partitions {
				if p.SizeBytes <= 0 {
					continue
				}
				pn := normalizePartName(p.Name)
				out.Partitions = append(out.Partitions, PartitionSpec{
					Name:      pn,
					SizeBytes: p.SizeBytes,
					InSuper:   true,
				})
			}
			out.PartitionCount = len(out.Partitions)
			return out, nil
		}
	}

	// 4. Single partition image / GSI system.img
	if sum, iErr := imgengine.InspectImage(cleaned); iErr == nil && sum.Filesystem != "unknown" {
		out.Kind = "partition_img"
		out.Filesystem = sum.Filesystem
		out.TotalBytes = sum.LogicalBytes
		pn := normalizePartName(baseName)
		if role == "gsi" {
			pn = "system"
			probeGSIMetadataFromImage(cleaned, sum, &out)
		}
		out.Partitions = append(out.Partitions, PartitionSpec{
			Name:       pn,
			SizeBytes:  sum.LogicalBytes,
			Filesystem: sum.Filesystem,
			InSuper:    isDynamicPartition(pn),
			ImagePath:  cleaned,
		})
		out.PartitionCount = len(out.Partitions)
		return out, nil
	}

	out.Kind = "external_file"
	return out, nil
}

func populateFromPayload(insp *payload.PayloadInspection, out *InputInspection) {
	out.IsIncremental = insp.IsIncremental
	out.MinorVersion = insp.MinorVersion
	out.PartialUpdate = insp.PartialUpdate
	out.IncrementalReasons = append([]string(nil), insp.IncrementalReasons...)
	out.IncrementalNotice = insp.IncrementalNotice
	if insp.DynamicPartitionMetadata != nil {
		// On Virtual A/B devices, dynamic partition groups include both *_a and *_b slots that share
		// the same physical super partition. Sum per-slot (a vs b vs unslotted) and take the max slot
		// instead of double-counting both slots.
		var slotA, slotB, unslotted int64
		for _, g := range insp.DynamicPartitionMetadata.Groups {
			if g.Size == 0 {
				continue
			}
			lowName := strings.ToLower(strings.TrimSpace(g.Name))
			switch {
			case strings.HasSuffix(lowName, "_a"):
				slotA += int64(g.Size)
			case strings.HasSuffix(lowName, "_b"):
				slotB += int64(g.Size)
			default:
				unslotted += int64(g.Size)
			}
		}
		budget := unslotted + max(slotA, slotB)
		if budget > 0 {
			out.SuperBudgetBytes = budget
		}
	}
	for _, p := range insp.Partitions {
		pn := normalizePartName(p.Name)
		out.Partitions = append(out.Partitions, PartitionSpec{
			Name:      pn,
			SizeBytes: int64(p.SizeBytes),
			InSuper:   isDynamicPartition(pn),
		})
	}
	out.PartitionCount = len(out.Partitions)
}

func inspectDirectorySource(root string, out *InputInspection) {
	partMap := make(map[string]PartitionSpec)

	addPart := func(spec PartitionSpec) {
		pn := normalizePartName(spec.Name)
		if pn == "" || pn == "work" || pn == "out" {
			return
		}
		spec.Name = pn
		spec.InSuper = isDynamicPartition(pn)
		if prev, ok := partMap[pn]; ok {
			if spec.WorkTreeDir != "" && prev.WorkTreeDir == "" {
				prev.WorkTreeDir = spec.WorkTreeDir
			}
			if spec.ImagePath != "" && prev.ImagePath == "" {
				prev.ImagePath = spec.ImagePath
			}
			if spec.SizeBytes > prev.SizeBytes {
				prev.SizeBytes = spec.SizeBytes
			}
			if spec.Filesystem != "" && prev.Filesystem == "" {
				prev.Filesystem = spec.Filesystem
			}
			partMap[pn] = prev
			return
		}
		partMap[pn] = spec
	}

	// Scan common OmniForge workspace layouts up to depth 4 (fast, bounded).
	rootDepth := strings.Count(filepath.ToSlash(root), "/")
	_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		depth := strings.Count(filepath.ToSlash(p), "/") - rootDepth
		if depth > 4 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		lower := strings.ToLower(base)
		if d.IsDir() {
			if lower == "out" || strings.HasPrefix(lower, ".") || strings.HasSuffix(lower, ".ctx") {
				return filepath.SkipDir
			}
			// Recognise ".../work/<partition>"
			if strings.EqualFold(filepath.Base(filepath.Dir(p)), "work") {
				sz := estimateDirBytesQuick(p)
				addPart(PartitionSpec{
					Name:        base,
					SizeBytes:   sz,
					WorkTreeDir: p,
				})
				return filepath.SkipDir
			}
			// Recognise direct partition folders containing build.prop / etc / app / bin
			if depth == 1 && (fileExists(filepath.Join(p, "build.prop")) || fileExists(filepath.Join(p, "etc", "build.prop"))) {
				sz := estimateDirBytesQuick(p)
				addPart(PartitionSpec{
					Name:        base,
					SizeBytes:   sz,
					WorkTreeDir: p,
				})
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(lower, ".img") {
			pn := normalizePartName(base)
			info, iErr := d.Info()
			var sz int64
			if iErr == nil {
				sz = info.Size()
			}
			fsType := ""
			if pn == "super" {
				if sum, sErr := imgengine.InspectImage(p); sErr == nil && sum.LogicalBytes > out.SuperBudgetBytes {
					out.SuperBudgetBytes = sum.LogicalBytes
				} else if sz > out.SuperBudgetBytes {
					out.SuperBudgetBytes = sz
				}
				return nil
			}
			if sum, iErr := imgengine.InspectImage(p); iErr == nil && sum.Filesystem != "unknown" {
				fsType = sum.Filesystem
				if sum.LogicalBytes > sz {
					sz = sum.LogicalBytes
				}
			}
			addPart(PartitionSpec{
				Name:       pn,
				SizeBytes:  sz,
				Filesystem: fsType,
				ImagePath:  p,
			})
		}
		return nil
	})

	// If root itself is a single unpacked partition worktree (has build.prop or system/build.prop)
	if len(partMap) == 0 {
		if fileExists(filepath.Join(root, "build.prop")) || fileExists(filepath.Join(root, "system", "build.prop")) || fileExists(filepath.Join(root, "etc", "build.prop")) {
			pn := normalizePartName(filepath.Base(root))
			addPart(PartitionSpec{
				Name:        pn,
				SizeBytes:   estimateDirBytesQuick(root),
				WorkTreeDir: root,
			})
		}
	}

	// Read build.prop if available for Model/Version/Arch/ABType
	enrichInspectionFromProps(root, out)

	for _, spec := range partMap {
		out.Partitions = append(out.Partitions, spec)
	}
	sort.Slice(out.Partitions, func(i, j int) bool { return out.Partitions[i].Name < out.Partitions[j].Name })
}

func probeGSIMetadataFromImage(imgPath string, sum imgengine.ImageSummary, out *InputInspection) {
	f, err := os.Open(imgPath)
	if err != nil {
		return
	}
	defer f.Close()

	var ra io.ReaderAt = f
	size := sum.FileBytes
	if sum.IsSparse {
		sp, sErr := sparse.OpenReaderAt(context.Background(), f, sum.FileBytes)
		if sErr != nil || sp == nil {
			return
		}
		ra = sp
		size = sp.Size()
	}

	var propBytes []byte
	switch sum.Filesystem {
	case "erofs":
		if efs, eErr := erofs.Open(io.NewSectionReader(ra, 0, size), erofs.WithCompressedMetadata()); eErr == nil {
			for _, candidate := range []string{"system/build.prop", "build.prop"} {
				if rc, oErr := efs.Open(candidate); oErr == nil {
					propBytes, _ = io.ReadAll(io.LimitReader(rc, 256*1024))
					_ = rc.Close()
					if candidate == "system/build.prop" {
						out.ABType = "A/B (system-as-root)"
					} else {
						out.ABType = "A-only"
					}
					break
				}
			}
		}
	case "ext4":
		if !sum.IsSparse {
			if fsys, eErr := ext4.Read(file.New(f, true), size, 0, 512); eErr == nil {
				defer fsys.Close()
				for _, candidate := range []string{"system/build.prop", "build.prop"} {
					if rc, oErr := fsys.OpenFile(candidate, os.O_RDONLY); oErr == nil {
						propBytes, _ = io.ReadAll(io.LimitReader(rc, 256*1024))
						_ = rc.Close()
						if candidate == "system/build.prop" {
							out.ABType = "A/B (system-as-root)"
						} else {
							out.ABType = "A-only"
						}
						break
					}
				}
			}
		}
	}

	if len(propBytes) > 0 {
		props := parsePropBytes(propBytes)
		applyPropsToInspection(props, out)
	}
}

func enrichInspectionFromProps(root string, out *InputInspection) {
	candidates := []string{
		filepath.Join(root, "system", "build.prop"),
		filepath.Join(root, "build.prop"),
		filepath.Join(root, "etc", "build.prop"),
	}
	for _, c := range candidates {
		if raw, err := os.ReadFile(c); err == nil {
			props := parsePropBytes(raw)
			applyPropsToInspection(props, out)
			if strings.HasSuffix(filepath.ToSlash(c), "/system/build.prop") && out.ABType == "" {
				out.ABType = "A/B (system-as-root)"
			}
			break
		}
	}
}

func applyPropsToInspection(props map[string]string, out *InputInspection) {
	if out.Arch == "" {
		if v := firstNonEmpty(props["ro.product.cpu.abi"], props["ro.system.product.cpu.abi"]); v != "" {
			out.Arch = v
		}
	}
	if out.AndroidVersion == "" {
		if v := firstNonEmpty(props["ro.build.version.release"], props["ro.system.build.version.release"]); v != "" {
			out.AndroidVersion = "Android " + v
		}
	}
	if out.Model == "" {
		if v := firstNonEmpty(props["ro.product.model"], props["ro.product.system.model"], props["ro.product.device"]); v != "" {
			out.Model = v
		}
	}
	if out.Version == "" {
		if v := firstNonEmpty(props["ro.build.version.incremental"], props["ro.system.build.version.incremental"], props["ro.build.display.id"]); v != "" {
			out.Version = v
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func estimateDirBytesQuick(root string) int64 {
	var total int64
	count := 0
	_ = filepath.WalkDir(root, func(_ string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		count++
		if count > 25000 {
			return filepath.SkipAll
		}
		return nil
	})
	return total
}

// BuildPartitionDecisionPlan merges donor, base, and optional GSI inspections into a dual-column
// partition decision table with default strategy and real-time super capacity accounting.
func BuildPartitionDecisionPlan(donor, base, gsi *InputInspection, portType PortType) PartitionDecisionPlan {
	donorByName := make(map[string]PartitionSpec)
	baseByName := make(map[string]PartitionSpec)
	allNames := make(map[string]bool)

	if donor != nil {
		for _, p := range donor.Partitions {
			donorByName[p.Name] = p
			allNames[p.Name] = true
		}
	}
	if gsi != nil {
		for _, p := range gsi.Partitions {
			donorByName[p.Name] = p
			allNames[p.Name] = true
		}
	}
	if base != nil {
		for _, p := range base.Partitions {
			baseByName[p.Name] = p
			allNames[p.Name] = true
		}
	}

	names := make([]string, 0, len(allNames))
	for n := range allNames {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		di, dj := isDynamicPartition(names[i]), isDynamicPartition(names[j])
		if di != dj {
			return di
		}
		return names[i] < names[j]
	})

	rows := make([]PartitionDecisionRow, 0, len(names))
	for _, n := range names {
		dp, hasD := donorByName[n]
		bp, hasB := baseByName[n]
		inSuper := dp.InSuper || bp.InSuper || isDynamicPartition(n)
		action := defaultPartitionAction(n, hasD, hasB, portType)
		est := estimatePartitionRowBytes(action, dp.SizeBytes, bp.SizeBytes)
		rows = append(rows, PartitionDecisionRow{
			Name:           n,
			InSuper:        inSuper,
			DonorSizeBytes: dp.SizeBytes,
			DonorFS:        dp.Filesystem,
			BaseSizeBytes:  bp.SizeBytes,
			BaseFS:         bp.Filesystem,
			Action:         action,
			EstimatedBytes: est,
		})
	}

	var budget int64
	if base != nil && base.SuperBudgetBytes > 0 {
		budget = base.SuperBudgetBytes
	} else if donor != nil && donor.SuperBudgetBytes > 0 {
		budget = donor.SuperBudgetBytes
	}

	plan := PartitionDecisionPlan{
		PortType:         portType,
		SuperBudgetBytes: budget,
		Rows:             rows,
	}
	RecalculatePartitionBudget(&plan)
	return plan
}

func defaultPartitionAction(name string, hasDonor, hasBase bool, portType PortType) string {
	if portType == PortGSI {
		if name == "system" && hasDonor {
			return "donor"
		}
		if hasBase {
			return "base"
		}
		return "drop"
	}
	if donorDefaultPartitions[name] {
		if hasDonor {
			return "donor"
		}
		if hasBase {
			return "base"
		}
	}
	if hasBase {
		return "base"
	}
	if hasDonor {
		return "donor"
	}
	return "drop"
}

func estimatePartitionRowBytes(action string, donorSize, baseSize int64) int64 {
	switch action {
	case "donor":
		return donorSize
	case "base":
		return baseSize
	case "merge":
		if donorSize > baseSize {
			return donorSize
		}
		return baseSize
	default:
		return 0
	}
}

// RecalculatePartitionBudget updates EstimatedBytes, SuperUsedBytes, and OverBudget on plan.
func RecalculatePartitionBudget(plan *PartitionDecisionPlan) {
	var used int64
	for i := range plan.Rows {
		r := &plan.Rows[i]
		r.EstimatedBytes = estimatePartitionRowBytes(r.Action, r.DonorSizeBytes, r.BaseSizeBytes)
		if r.InSuper && r.Action != "drop" {
			used += r.EstimatedBytes
		}
	}
	plan.SuperUsedBytes = used
	plan.OverBudget = plan.SuperBudgetBytes > 0 && used > plan.SuperBudgetBytes
}

// CompareProps scans donorRoot and baseRoot for .prop files grouped by partition/file,
// detects conflicts and unique keys, and proposes default merge choices.
func CompareProps(donorRoot, baseRoot string) (PropMergeReport, error) {
	donorProps := scanPropsByGroup(strings.TrimSpace(donorRoot))
	baseProps := scanPropsByGroup(strings.TrimSpace(baseRoot))

	groupSet := make(map[string]bool)
	for g := range donorProps {
		groupSet[g] = true
	}
	for g := range baseProps {
		groupSet[g] = true
	}
	groups := make([]string, 0, len(groupSet))
	for g := range groupSet {
		groups = append(groups, g)
	}
	sort.Strings(groups)

	report := PropMergeReport{
		DonorRoot: donorRoot,
		BaseRoot:  baseRoot,
		Groups:    groups,
		Items:     []PropDiffItem{},
	}

	for _, g := range groups {
		dm := donorProps[g]
		bm := baseProps[g]
		keySet := make(map[string]bool)
		for k := range dm {
			keySet[k] = true
		}
		for k := range bm {
			keySet[k] = true
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			dv, hasD := dm[k]
			bv, hasB := bm[k]
			report.TotalKeys++
			if hasD && hasB && dv == bv {
				continue // identical; no conflict
			}
			var kind string
			switch {
			case hasD && hasB:
				kind = "conflict"
				report.ConflictCount++
			case hasD:
				kind = "donor_only"
				report.DonorOnly++
			default:
				kind = "base_only"
				report.BaseOnly++
			}
			suggested := DefaultPropChoice(g, k, hasD, hasB)
			report.Items = append(report.Items, PropDiffItem{
				Group:           g,
				Key:             k,
				DonorValue:      dv,
				BaseValue:       bv,
				Kind:            kind,
				SuggestedChoice: suggested,
				Choice:          suggested,
			})
		}
	}
	return report, nil
}

// DefaultPropChoice applies the default porting heuristic:
// device/hardware/vendor/odm identity -> base; system OS/version/UI -> donor.
func DefaultPropChoice(group, key string, hasDonor, hasBase bool) string {
	if !hasDonor && hasBase {
		return "base"
	}
	if hasDonor && !hasBase {
		return "donor"
	}
	gLow := strings.ToLower(group)
	kLow := strings.ToLower(key)

	if strings.HasPrefix(gLow, "vendor/") || strings.HasPrefix(gLow, "odm/") {
		return "base"
	}
	for _, basePrefix := range []string{
		"ro.product.vendor.", "ro.product.odm.", "ro.product.board", "ro.product.device",
		"ro.product.model", "ro.product.name", "ro.product.brand", "ro.product.manufacturer",
		"ro.product.mod_device", "ro.product.build.fingerprint", "ro.build.fingerprint",
		"ro.board.", "ro.hardware", "ro.boot.",
		"ro.vendor.", "ro.odm.", "ro.sf.lcd_density", "ro.ril.", "vendor.", "persist.vendor.",
		"ro.opengles.", "ro.dalvik.vm.", "ro.crypto.", "ro.frp.",
	} {
		if strings.HasPrefix(kLow, basePrefix) {
			return "base"
		}
	}
	for _, donorPrefix := range []string{
		"ro.system.", "ro.product.system.", "ro.product.product.", "ro.miui.", "ro.mi.os.",
		"ro.build.version.", "ro.build.display.id", "ro.build.date", "ro.rom.", "persist.sys.",
		"ro.oplus.", "ro.flyme.",
	} {
		if strings.HasPrefix(kLow, donorPrefix) {
			return "donor"
		}
	}
	return "base"
}

func scanPropsByGroup(root string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	if root == "" {
		return out
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return out
	}

	_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			low := strings.ToLower(d.Name())
			if low == "out" || strings.HasPrefix(low, ".") || strings.HasSuffix(low, ".ctx") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".prop") {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil || info.Size() > 2<<20 {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return nil
		}
		group := normalizePropGroup(filepath.ToSlash(rel))
		parsed := parsePropBytes(raw)
		if len(parsed) == 0 {
			return nil
		}
		if out[group] == nil {
			out[group] = make(map[string]string, len(parsed))
		}
		for k, v := range parsed {
			out[group][k] = v
		}
		return nil
	})
	return out
}

func normalizePropGroup(relSlash string) string {
	parts := strings.Split(strings.Trim(relSlash, "/"), "/")
	fileBase := parts[len(parts)-1]
	// Collapse OmniForge workspace prefixes like:
	//   "03-已解包分区/product/work/etc/build.prop" -> "product/build.prop"
	//   "03-已解包分区/system/work/system/build.prop" -> "system/build.prop"
	for i := 0; i < len(parts); i++ {
		if strings.EqualFold(parts[i], "work") {
			if i > 0 {
				prev := normalizePartName(parts[i-1])
				if dynamicSuperPartitions[prev] || prev == "vendor" || prev == "odm" || prev == "boot" {
					return prev + "/" + fileBase
				}
			}
			if i+1 < len(parts) {
				next := normalizePartName(parts[i+1])
				if dynamicSuperPartitions[next] || next == "vendor" || next == "odm" {
					return next + "/" + fileBase
				}
			}
			if i > 0 && parts[i-1] != "" {
				return normalizePartName(parts[i-1]) + "/" + fileBase
			}
		}
	}
	if len(parts) >= 2 {
		for _, p := range parts {
			low := normalizePartName(p)
			if dynamicSuperPartitions[low] {
				return low + "/" + fileBase
			}
		}
	}
	return path.Base(relSlash)
}

func parsePropBytes(raw []byte) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

var (
	xmlFeatureRe = regexp.MustCompile(`<feature\s+[^>]*name="([^"]+)"`)
	xmlBoolRe    = regexp.MustCompile(`<bool\s+[^>]*name="([^"]+)"[^>]*>([^<]*)</bool>`)
	xmlIntRe     = regexp.MustCompile(`<integer\s+[^>]*name="([^"]+)"[^>]*>([^<]*)</integer>`)
	xmlStrRe     = regexp.MustCompile(`<string\s+[^>]*name="([^"]+)"[^>]*>([^<]*)</string>`)
)

// CompareFeatures scans donorRoot and baseRoot for Android feature/permission/sysconfig XML
// differences and returns toggleable feature items.
func CompareFeatures(donorRoot, baseRoot string) (FeatureDiffReport, error) {
	donorFeats := scanFeaturesMap(strings.TrimSpace(donorRoot))
	baseFeats := scanFeaturesMap(strings.TrimSpace(baseRoot))

	allKeys := make(map[string]bool)
	for k := range donorFeats {
		allKeys[k] = true
	}
	for k := range baseFeats {
		allKeys[k] = true
	}
	keys := make([]string, 0, len(allKeys))
	for k := range allKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	rep := FeatureDiffReport{
		DonorRoot: donorRoot,
		BaseRoot:  baseRoot,
		Items:     []FeatureDiffItem{},
	}
	for _, k := range keys {
		df, hasD := donorFeats[k]
		bf, hasB := baseFeats[k]
		if hasD && hasB && df.value == bf.value {
			continue
		}
		item := FeatureDiffItem{
			Category:   df.category,
			File:       df.file,
			Name:       df.name,
			DonorValue: df.value,
			BaseValue:  bf.value,
		}
		if !hasD {
			item.Category = bf.category
			item.File = bf.file
			item.Name = bf.name
		}
		switch {
		case hasD && hasB:
			item.Kind = "conflict"
			item.Choice = "base"
			rep.ConflictCount++
		case hasD:
			item.Kind = "donor_only"
			item.Choice = "donor"
		default:
			item.Kind = "base_only"
			item.Choice = "base"
		}
		rep.Items = append(rep.Items, item)
	}
	rep.TotalItems = len(rep.Items)
	return rep, nil
}

type scannedFeature struct {
	category string
	file     string
	name     string
	value    string
}

func scanFeaturesMap(root string) map[string]scannedFeature {
	out := make(map[string]scannedFeature)
	if root == "" {
		return out
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return out
	}

	_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			low := strings.ToLower(d.Name())
			if low == "out" || strings.HasPrefix(low, ".") || strings.HasSuffix(low, ".ctx") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".xml") {
			return nil
		}
		slash := strings.ToLower(filepath.ToSlash(p))
		category := ""
		switch {
		case strings.Contains(slash, "/etc/device_features/"):
			category = "device_features"
		case strings.Contains(slash, "/etc/permissions/"):
			category = "permissions"
		case strings.Contains(slash, "/etc/sysconfig/"):
			category = "sysconfig"
		default:
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil || info.Size() > 1<<20 {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		text := string(raw)
		fileBase := d.Name()
		record := func(name, val string) {
			key := category + "|" + name
			out[key] = scannedFeature{category: category, file: fileBase, name: name, value: val}
		}
		for _, m := range xmlFeatureRe.FindAllStringSubmatch(text, -1) {
			record(m[1], "enabled")
		}
		for _, m := range xmlBoolRe.FindAllStringSubmatch(text, -1) {
			record(m[1], strings.TrimSpace(m[2]))
		}
		for _, m := range xmlIntRe.FindAllStringSubmatch(text, -1) {
			record(m[1], strings.TrimSpace(m[2]))
		}
		for _, m := range xmlStrRe.FindAllStringSubmatch(text, -1) {
			record(m[1], strings.TrimSpace(m[2]))
		}
		return nil
	})
	return out
}
