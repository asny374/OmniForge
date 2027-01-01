package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/f2fs"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/sdat"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// SmartUnpackItem describes the smart-routing outcome for one input or penetrated logical image.
type SmartUnpackItem struct {
	SourceName    string `json:"sourceName"`
	SourcePath    string `json:"sourcePath,omitempty"`
	ParentName    string `json:"parentName,omitempty"`
	Role          string `json:"role"` // "filesystem" | "super" | "boot" | "vendor_boot" | "f2fs" | "vbmeta" | "firmware"
	PartitionName string `json:"partitionName,omitempty"`
	Filesystem    string `json:"filesystem,omitempty"`
	WorkDir       string `json:"workDir,omitempty"`
	ProjectDir    string `json:"projectDir,omitempty"`
	FileCount     int    `json:"fileCount,omitempty"`
	SizeBytes     int64  `json:"sizeBytes,omitempty"`
	Status        string `json:"status"` // "unpacked" | "extracted_only" | "skipped" | "failed"
	Message       string `json:"message,omitempty"`
}

// SmartUnpackResult summarizes a smart penetrating unpack task across mixed image roles.
type SmartUnpackResult struct {
	Origin          string            `json:"origin"`
	SourceLabel     string            `json:"sourceLabel"`
	OutputDir       string            `json:"outputDir"`
	Total           int               `json:"total"`
	UnpackedCount   int               `json:"unpackedCount"`
	ExtractedCount  int               `json:"extractedCount"`
	SkippedCount    int               `json:"skippedCount"`
	FailedCount     int               `json:"failedCount"`
	PenetratedSuper bool              `json:"penetratedSuper,omitempty"`
	Items           []SmartUnpackItem `json:"items"`
}

type smartFSJob struct {
	itemIdx    int
	path       string
	parentName string
	filesystem string
	sizeBytes  int64
}

func boundedParallelWorkers(total int) int {
	if total <= 1 {
		return 1
	}
	w := runtime.NumCPU() / 2
	if w < 2 {
		w = 2
	}
	if w > 4 {
		w = 4
	}
	if w > total {
		w = total
	}
	return w
}

func sanitizeDirToken(raw, fallback string) string {
	cleaned := strings.TrimSpace(strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
	).Replace(raw))
	cleaned = strings.Trim(cleaned, ". ")
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

func hasMagicPrefix(path string, magic []byte) bool {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(magic))
	n, err := f.ReadAt(buf, 0)
	if err != nil || n != len(magic) {
		return false
	}
	for i := range magic {
		if buf[i] != magic[i] {
			return false
		}
	}
	return true
}

func tallySmartUnpackResult(res *SmartUnpackResult) {
	res.Total = len(res.Items)
	res.UnpackedCount = 0
	res.ExtractedCount = 0
	res.SkippedCount = 0
	res.FailedCount = 0
	for _, it := range res.Items {
		switch it.Status {
		case "unpacked":
			res.UnpackedCount++
		case "extracted_only":
			res.ExtractedCount++
		case "skipped":
			res.SkippedCount++
		case "failed":
			res.FailedCount++
		}
	}
}

func (s *Service) smartUnpackFileList(
	ctx context.Context,
	rep taskqueue.Reporter,
	origin string,
	sourceLabel string,
	baseOutDir string,
	inputs []string,
	penetrateSuper bool,
	outputRoot string,
	basePct float64,
	spanPct float64,
) (SmartUnpackResult, error) {
	startTime := time.Now()
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	if err := os.MkdirAll(outputRoot, 0o755); err != nil {
		return SmartUnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建智能解包输出根目录。", outputRoot, err)
	}
	canonOutRoot, err := canonicalDir(outputRoot)
	if err != nil {
		canonOutRoot = outputRoot
	}
	if strings.TrimSpace(baseOutDir) == "" {
		baseOutDir = canonOutRoot
	}
	toolsWorkDir := s.settingsMgr.Get().Paths.ToolsWorkDir
	groupedWorkspace := origin == "fastboot_archive" ||
		origin == "payload" ||
		origin == "remote_payload" ||
		origin == "payload_remote" ||
		origin == "sdat_zip" ||
		origin == "fastboot_project"

	kernelOutParent := canonOutRoot
	f2fsOutParent := canonOutRoot
	partitionsOutParent := canonOutRoot
	if groupedWorkspace {
		kernelOutParent = filepath.Join(baseOutDir, wsDirKernelBoot)
		f2fsOutParent = filepath.Join(baseOutDir, wsDirF2FS)
		partitionsOutParent = filepath.Join(baseOutDir, wsDirPartitions)
	}

	res := SmartUnpackResult{
		Origin:      origin,
		SourceLabel: sourceLabel,
		OutputDir:   baseOutDir,
		Items:       make([]SmartUnpackItem, 0, len(inputs)),
	}

	reportSub := func(frac float64, msg string) {
		if rep == nil {
			return
		}
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		rep.Report(basePct+spanPct*frac, msg)
	}

	var totalBytes int64
	fsJobs := make([]smartFSJob, 0, len(inputs))

	inspectSpan := 0.35
	if len(inputs) == 0 {
		return res, apperr.New(apperr.CodeInvalidPath, "没有可处理的镜像文件，请先选择有效的固件包或分区镜像。", "")
	}

	// Helper to route a single image file (top-level or penetrated from super.img).
	routeOne := func(srcPath, parentName string, allowSuper bool) error {
		if err := ctx.Err(); err != nil {
			return apperr.Wrap(apperr.CodeTaskCancelled, "智能解包已取消。", srcPath, err)
		}
		cleanPath := filepath.Clean(strings.TrimSpace(srcPath))
		sourceName := filepath.Base(cleanPath)
		partName := inferPartitionNameFromPath(cleanPath)

		st, statErr := os.Stat(cleanPath)
		if statErr != nil || !st.Mode().IsRegular() {
			err := statErr
			if err == nil {
				err = apperr.New(apperr.CodeInvalidPath, "输入路径不是普通镜像文件。", cleanPath)
			}
			s.logger.LogError("smart_unpack", err)
			res.Items = append(res.Items, SmartUnpackItem{
				SourceName:    sourceName,
				SourcePath:    cleanPath,
				ParentName:    parentName,
				Role:          "firmware",
				PartitionName: partName,
				Status:        "failed",
				Message:       apperr.ToPublic(err).UserMessage,
			})
			return nil
		}
		sizeBytes := st.Size()
		totalBytes += sizeBytes

		// 1. vendor_boot (VNDRBOOT magic)
		if bootimg.IsVendorBoot(cleanPath) {
			item := SmartUnpackItem{
				SourceName:    sourceName,
				SourcePath:    cleanPath,
				ParentName:    parentName,
				Role:          "vendor_boot",
				PartitionName: partName,
				SizeBytes:     sizeBytes,
			}
			vbRes, vbErr := s.smartUnpackVendorBoot(cleanPath, kernelOutParent, groupedWorkspace)
			if vbErr != nil {
				s.logger.LogError("smart_unpack", vbErr)
				item.Status = "failed"
				item.Message = apperr.ToPublic(vbErr).UserMessage
			} else {
				entries := 0
				for _, frag := range vbRes.Fragments {
					entries += frag.EntryCount
				}
				if entries == 0 {
					entries = len(vbRes.Fragments)
				}
				item.WorkDir = vbRes.WorkDir
				item.ProjectDir = vbRes.WorkDir
				item.FileCount = entries
				item.Status = "unpacked"
				item.Message = fmt.Sprintf("已解包 vendor_boot v%d（%d 个 ramdisk 分片）", vbRes.Info.HeaderVersion, len(vbRes.Fragments))
			}
			res.Items = append(res.Items, item)
			return nil
		}

		// 2. Android boot / init_boot (ANDROID! magic + full ParseFile validation)
		if hasMagicPrefix(cleanPath, []byte(bootimg.BootMagic)) {
			if _, parseErr := bootimg.ParseFile(cleanPath); parseErr == nil {
				item := SmartUnpackItem{
					SourceName:    sourceName,
					SourcePath:    cleanPath,
					ParentName:    parentName,
					Role:          "boot",
					PartitionName: partName,
					SizeBytes:     sizeBytes,
				}
				bRes, bErr := s.smartUnpackBoot(cleanPath, kernelOutParent, groupedWorkspace)
				if bErr != nil {
					s.logger.LogError("smart_unpack", bErr)
					item.Status = "failed"
					item.Message = apperr.ToPublic(bErr).UserMessage
				} else {
					item.WorkDir = bRes.WorkDir
					item.ProjectDir = bRes.WorkDir
					item.FileCount = bRes.Meta.RamdiskEntryCount
					item.Status = "unpacked"
					item.Message = fmt.Sprintf("已解包 Boot v%d（%s，%d 项 Ramdisk）", bRes.Meta.HeaderVersion, bRes.Meta.RamdiskFormat, bRes.Meta.RamdiskEntryCount)
				}
				res.Items = append(res.Items, item)
				return nil
			}
		}

		// 3. Android Dynamic Super image (LP metadata)
		if allowSuper {
			if supImg, supErr := superimage.Open(ctx, cleanPath, 0); supErr == nil {
				defer supImg.Close()
				if !penetrateSuper {
					res.Items = append(res.Items, SmartUnpackItem{
						SourceName:    sourceName,
						SourcePath:    cleanPath,
						ParentName:    parentName,
						Role:          "super",
						PartitionName: partName,
						SizeBytes:     sizeBytes,
						Status:        "extracted_only",
						Message:       "已提取 super.img（未开启穿透解包，可前往 Super 动态分区预览）",
					})
					return nil
				}

				// Penetrate super.img: extract all non-empty readable logical partitions
				var readable []superimage.Partition
				var totalLogical int64
				for _, part := range supImg.Layout.Partitions {
					if part.SizeBytes <= 0 || part.Unavailable != "" {
						continue
					}
					outName := part.Name + ".img"
					if !filepath.IsLocal(outName) || filepath.Base(outName) != outName {
						continue
					}
					readable = append(readable, part)
					totalLogical += part.SizeBytes
				}

				stem := sanitizeDirToken(strings.TrimSuffix(sourceName, filepath.Ext(sourceName)), "super")
				var logicalDir string
				var mkErr error
				if groupedWorkspace {
					if strings.EqualFold(stem, "super") {
						logicalDir = filepath.Join(baseOutDir, wsDirSuperLogical)
					} else {
						logicalDir = filepath.Join(baseOutDir, wsDirSuperLogical, stem)
					}
					mkErr = os.MkdirAll(logicalDir, 0o755)
				} else {
					logicalDir, mkErr = createReadableDir(canonOutRoot, "super-批量提取", stem)
					if mkErr == nil {
						if canonLogical, cErr := canonicalDir(logicalDir); cErr == nil {
							_ = s.recordProjectOutput(canonLogical)
						} else {
							_ = s.recordProjectOutput(logicalDir)
						}
					}
				}
				if mkErr != nil {
					s.logger.LogError("smart_unpack", mkErr)
					res.Items = append(res.Items, SmartUnpackItem{
						SourceName:    sourceName,
						SourcePath:    cleanPath,
						ParentName:    parentName,
						Role:          "super",
						PartitionName: partName,
						SizeBytes:     sizeBytes,
						Status:        "failed",
						Message:       apperr.ToPublic(mkErr).UserMessage,
					})
					return nil
				}

				if len(readable) == 0 {
					res.Items = append(res.Items, SmartUnpackItem{
						SourceName:    sourceName,
						SourcePath:    cleanPath,
						ParentName:    parentName,
						Role:          "super",
						PartitionName: partName,
						SizeBytes:     sizeBytes,
						Status:        "extracted_only",
						Message:       "super.img 不含可提取的非空逻辑分区",
					})
					return nil
				}

				res.PenetratedSuper = true
				extractedLogical := make([]string, 0, len(readable))
				var doneLogical int64
				if totalLogical <= 0 {
					totalLogical = 1
				}
				for lIdx, part := range readable {
					if err := ctx.Err(); err != nil {
						return apperr.Wrap(apperr.CodeTaskCancelled, "穿透提取 super.img 已取消。", part.Name, err)
					}
					baseDone := doneLogical
					destImg := filepath.Join(logicalDir, part.Name+".img")
					exRes, exErr := supImg.Extract(ctx, part.Name, destImg, func(cur, _ int64) {
						frac := 0.05 + 0.30*float64(baseDone+cur)/float64(totalLogical)
						reportSub(frac, fmt.Sprintf("穿透 super [%d/%d] 正在提取 %s", lIdx+1, len(readable), part.Name))
					})
					if exErr != nil {
						s.logger.LogError("smart_unpack", exErr)
						res.Items = append(res.Items, SmartUnpackItem{
							SourceName:    part.Name + ".img",
							SourcePath:    destImg,
							ParentName:    sourceName,
							Role:          "filesystem",
							PartitionName: part.Name,
							SizeBytes:     part.SizeBytes,
							Status:        "failed",
							Message:       apperr.ToPublic(exErr).UserMessage,
						})
						continue
					}
					doneLogical += exRes.Partition.SizeBytes
					extractedLogical = append(extractedLogical, exRes.ImagePath)
				}

				res.Items = append(res.Items, SmartUnpackItem{
					SourceName:    sourceName,
					SourcePath:    cleanPath,
					ParentName:    parentName,
					Role:          "super",
					PartitionName: partName,
					WorkDir:       logicalDir,
					ProjectDir:    logicalDir,
					FileCount:     len(extractedLogical),
					SizeBytes:     sizeBytes,
					Status:        "unpacked",
					Message:       fmt.Sprintf("已穿透提取 %d 个非空逻辑分区", len(extractedLogical)),
				})

				// Feed extracted logical partitions into smart routing (disallow recursive super)
				for _, logicalPath := range extractedLogical {
					if err := ctx.Err(); err != nil {
						return apperr.Wrap(apperr.CodeTaskCancelled, "智能解包已取消。", logicalPath, err)
					}
					lName := filepath.Base(logicalPath)
					lPart := inferPartitionNameFromPath(logicalPath)
					var lSize int64
					if lst, lErr := os.Stat(logicalPath); lErr == nil {
						lSize = lst.Size()
					}
					totalBytes += lSize
					if summary, iErr := imgengine.InspectImage(logicalPath); iErr == nil && (summary.Filesystem == "erofs" || summary.Filesystem == "ext4") {
						itemIdx := len(res.Items)
						res.Items = append(res.Items, SmartUnpackItem{
							SourceName:    lName,
							SourcePath:    logicalPath,
							ParentName:    sourceName,
							Role:          "filesystem",
							PartitionName: lPart,
							Filesystem:    summary.Filesystem,
							SizeBytes:     lSize,
							Status:        "skipped",
						})
						fsJobs = append(fsJobs, smartFSJob{
							itemIdx:    itemIdx,
							path:       logicalPath,
							parentName: sourceName,
							filesystem: summary.Filesystem,
							sizeBytes:  lSize,
						})
					} else if f2fs.IsF2FSFile(logicalPath) {
						fItem := SmartUnpackItem{
							SourceName:    lName,
							SourcePath:    logicalPath,
							ParentName:    sourceName,
							Role:          "f2fs",
							PartitionName: lPart,
							Filesystem:    "f2fs",
							SizeBytes:     lSize,
						}
						fRes, fErr := s.smartUnpackF2FS(ctx, logicalPath, f2fsOutParent, groupedWorkspace)
						if fErr != nil {
							s.logger.LogError("smart_unpack", fErr)
							fItem.Status = "failed"
							fItem.Message = apperr.ToPublic(fErr).UserMessage
						} else {
							fItem.WorkDir = fRes.OutputDir
							fItem.ProjectDir = fRes.OutputDir
							fItem.FileCount = fRes.FilesExtracted
							fItem.Status = "unpacked"
							fItem.Message = fmt.Sprintf("已只读提取 F2FS（%d 文件 / %d 目录）", fRes.FilesExtracted, fRes.DirsExtracted)
						}
						res.Items = append(res.Items, fItem)
					} else {
						res.Items = append(res.Items, SmartUnpackItem{
							SourceName:    lName,
							SourcePath:    logicalPath,
							ParentName:    sourceName,
							Role:          "firmware",
							PartitionName: lPart,
							SizeBytes:     lSize,
							Status:        "extracted_only",
							Message:       "底层二进制固件镜像（非文件系统分区，已保留原 .img 文件）",
						})
					}
				}
				return nil
			}
		}

		// 4. EROFS / ext4 filesystem partition -> queue for parallel unpack
		if summary, iErr := imgengine.InspectImage(cleanPath); iErr == nil && (summary.Filesystem == "erofs" || summary.Filesystem == "ext4") {
			itemIdx := len(res.Items)
			res.Items = append(res.Items, SmartUnpackItem{
				SourceName:    sourceName,
				SourcePath:    cleanPath,
				ParentName:    parentName,
				Role:          "filesystem",
				PartitionName: partName,
				Filesystem:    summary.Filesystem,
				SizeBytes:     sizeBytes,
				Status:        "skipped",
			})
			fsJobs = append(fsJobs, smartFSJob{
				itemIdx:    itemIdx,
				path:       cleanPath,
				parentName: parentName,
				filesystem: summary.Filesystem,
				sizeBytes:  sizeBytes,
			})
			return nil
		}

		// 5. F2FS read-only extraction
		if f2fs.IsF2FSFile(cleanPath) {
			item := SmartUnpackItem{
				SourceName:    sourceName,
				SourcePath:    cleanPath,
				ParentName:    parentName,
				Role:          "f2fs",
				PartitionName: partName,
				Filesystem:    "f2fs",
				SizeBytes:     sizeBytes,
			}
			fRes, fErr := s.smartUnpackF2FS(ctx, cleanPath, f2fsOutParent, groupedWorkspace)
			if fErr != nil {
				s.logger.LogError("smart_unpack", fErr)
				item.Status = "failed"
				item.Message = apperr.ToPublic(fErr).UserMessage
			} else {
				item.WorkDir = fRes.OutputDir
				item.ProjectDir = fRes.OutputDir
				item.FileCount = fRes.FilesExtracted
				item.Status = "unpacked"
				item.Message = fmt.Sprintf("已只读提取 F2FS（%d 文件 / %d 目录）", fRes.FilesExtracted, fRes.DirsExtracted)
			}
			res.Items = append(res.Items, item)
			return nil
		}

		// 6. Standalone AVB vbmeta image (AVB0 magic or avb.InspectImage Kind == "vbmeta")
		isVBMeta := hasMagicPrefix(cleanPath, []byte("AVB0"))
		if !isVBMeta {
			if avbInsp, avbErr := avb.InspectImage(ctx, cleanPath); avbErr == nil && avbInsp.Kind == "vbmeta" {
				isVBMeta = true
			}
		}
		if isVBMeta {
			res.Items = append(res.Items, SmartUnpackItem{
				SourceName:    sourceName,
				SourcePath:    cleanPath,
				ParentName:    parentName,
				Role:          "vbmeta",
				PartitionName: partName,
				SizeBytes:     sizeBytes,
				Status:        "extracted_only",
				Message:       "AVB 校验头镜像，已保留原文件（请前往「AVB 签名」检查或重签）",
			})
			return nil
		}

		// 7. Fallback: raw firmware / modem / bootloader binary
		res.Items = append(res.Items, SmartUnpackItem{
			SourceName:    sourceName,
			SourcePath:    cleanPath,
			ParentName:    parentName,
			Role:          "firmware",
			PartitionName: partName,
			SizeBytes:     sizeBytes,
			Status:        "extracted_only",
			Message:       "底层二进制固件镜像（非文件系统分区，已保留原 .img 文件）",
		})
		return nil
	}

	for idx, src := range inputs {
		reportSub(inspectSpan*float64(idx)/float64(len(inputs)), fmt.Sprintf("[%d/%d] 正在识别并路由 %s", idx+1, len(inputs), filepath.Base(src)))
		if err := routeOne(src, "", true); err != nil {
			return SmartUnpackResult{}, err
		}
	}

	// Parallel filesystem unpack phase for all queued EROFS / ext4 images
	if len(fsJobs) > 0 {
		workers := boundedParallelWorkers(len(fsJobs))
		jobCh := make(chan int, len(fsJobs))
		for i := range fsJobs {
			jobCh <- i
		}
		close(jobCh)

		var mu sync.Mutex
		perJobPct := make([]float64, len(fsJobs))
		completed := 0

		reportFSProgress := func(stage string) {
			var sum float64
			for _, p := range perJobPct {
				sum += p
			}
			frac := inspectSpan + (1.0-inspectSpan)*(sum/(100.0*float64(len(fsJobs))))
			reportSub(frac, stage)
		}

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for jIdx := range jobCh {
					if ctx.Err() != nil {
						return
					}
					job := fsJobs[jIdx]
					baseName := filepath.Base(job.path)
					partLabel := inferPartitionLabelFromSource(job.path)
					var project partitionProject
					var pErr error
					if groupedWorkspace {
						project, pErr = s.newNestedPartitionProject(partitionsOutParent, partLabel)
					} else {
						project, pErr = s.newPartitionProjectNamed(canonOutRoot, partLabel)
					}
					if pErr != nil {
						s.logger.LogError("smart_unpack", pErr)
						mu.Lock()
						res.Items[job.itemIdx].Status = "failed"
						res.Items[job.itemIdx].Message = apperr.ToPublic(pErr).UserMessage
						perJobPct[jIdx] = 100
						completed++
						reportFSProgress(fmt.Sprintf("并行解包文件系统 [%d/%d] %s 失败", completed, len(fsJobs), baseName))
						mu.Unlock()
						continue
					}

					unpacked, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
						ImagePath:    job.path,
						WorkTreeDir:  project.WorkTree,
						ContextDir:   project.ContextDir,
						ToolsWorkDir: toolsWorkDir,
						TempDir:      project.Dir,
					}, func(subPct float64, stage string) {
						mu.Lock()
						if subPct > perJobPct[jIdx] {
							perJobPct[jIdx] = subPct
						}
						reportFSProgress(fmt.Sprintf("并行解包 [%d/%d] %s · %s", completed, len(fsJobs), baseName, stage))
						mu.Unlock()
					})
					if uErr != nil {
						discardNewPartitionProject(project)
						s.logger.LogError("smart_unpack", uErr)
						mu.Lock()
						res.Items[job.itemIdx].Status = "failed"
						res.Items[job.itemIdx].Message = apperr.ToPublic(uErr).UserMessage
						perJobPct[jIdx] = 100
						completed++
						reportFSProgress(fmt.Sprintf("并行解包文件系统 [%d/%d] %s 失败", completed, len(fsJobs), baseName))
						mu.Unlock()
						continue
					}

					if rErr := project.register(); rErr != nil {
						discardNewPartitionProject(project)
						s.logger.LogError("smart_unpack", rErr)
						mu.Lock()
						res.Items[job.itemIdx].Status = "failed"
						res.Items[job.itemIdx].Message = apperr.ToPublic(rErr).UserMessage
						perJobPct[jIdx] = 100
						completed++
						reportFSProgress(fmt.Sprintf("并行解包文件系统 [%d/%d] %s 登记失败", completed, len(fsJobs), baseName))
						mu.Unlock()
						continue
					}

					mu.Lock()
					res.Items[job.itemIdx].PartitionName = unpacked.PartitionName
					res.Items[job.itemIdx].Filesystem = unpacked.Filesystem
					res.Items[job.itemIdx].WorkDir = unpacked.WorkTreeDir
					res.Items[job.itemIdx].ProjectDir = project.Dir
					res.Items[job.itemIdx].FileCount = unpacked.FileCount
					res.Items[job.itemIdx].Status = "unpacked"
					res.Items[job.itemIdx].Message = fmt.Sprintf("已解包 %s 文件系统（%d 个文件）", strings.ToUpper(unpacked.Filesystem), unpacked.FileCount)
					perJobPct[jIdx] = 100
					completed++
					reportFSProgress(fmt.Sprintf("并行解包文件系统 [%d/%d] 完成 %s", completed, len(fsJobs), baseName))
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return SmartUnpackResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "并行智能解包已取消。", sourceLabel, err)
		}
	}

	tallySmartUnpackResult(&res)
	if groupedWorkspace {
		writeWorkspaceGuide(baseOutDir, res)
	}
	if res.Total > 0 && res.UnpackedCount == 0 && res.ExtractedCount == 0 && res.FailedCount > 0 {
		return res, apperr.New(apperr.CodeImageUnpackFailed, fmt.Sprintf("全部 %d 个待处理条目均解包失败，详情请查看日志。", res.FailedCount), sourceLabel)
	}
	reportSub(1, fmt.Sprintf("智能解包完成：已解包 %d / 仅保留 %d / 失败 %d", res.UnpackedCount, res.ExtractedCount, res.FailedCount))
	s.logger.LogSpan(
		"smart_unpack",
		fmt.Sprintf("%s:%s", origin, sourceLabel),
		startTime,
		totalBytes,
		fmt.Sprintf("total=%d unpacked=%d extracted=%d skipped=%d failed=%d penetratedSuper=%t",
			res.Total, res.UnpackedCount, res.ExtractedCount, res.SkippedCount, res.FailedCount, res.PenetratedSuper),
	)
	return res, nil
}

func (s *Service) smartUnpackBoot(srcPath, parentDir string, nested bool) (bootimg.UnpackDirResult, error) {
	base := inferPartitionLabelFromSource(srcPath)
	if base == "" {
		base = "boot"
	}
	var dir string
	var err error
	if nested {
		dir, err = createNamedSubDir(parentDir, base)
	} else {
		dir, err = createReadableDir(parentDir, "Boot解包", base)
	}
	if err != nil {
		return bootimg.UnpackDirResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 Boot 工程子目录。", parentDir, err)
	}
	canonDir, cErr := canonicalDir(dir)
	if cErr != nil {
		canonDir = dir
	}
	if err := s.recordProjectOutput(canonDir); err != nil {
		_ = os.RemoveAll(dir)
		return bootimg.UnpackDirResult{}, err
	}
	res, err := bootimg.UnpackToDir(srcPath, dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.removeProjectOutputRecord(canonDir)
		return bootimg.UnpackDirResult{}, err
	}
	return res, nil
}

func (s *Service) smartUnpackVendorBoot(srcPath, parentDir string, nested bool) (bootimg.VendorBootUnpackResult, error) {
	base := inferPartitionLabelFromSource(srcPath)
	if base == "" {
		base = "vendor_boot"
	}
	var dir string
	var err error
	if nested {
		dir, err = createNamedSubDir(parentDir, base)
	} else {
		dir, err = createReadableDir(parentDir, "VendorBoot解包", base)
	}
	if err != nil {
		return bootimg.VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 解包目录。", parentDir, err)
	}
	canonDir, cErr := canonicalDir(dir)
	if cErr != nil {
		canonDir = dir
	}
	if err := s.recordProjectOutput(canonDir); err != nil {
		_ = os.RemoveAll(dir)
		return bootimg.VendorBootUnpackResult{}, err
	}
	res, err := bootimg.UnpackVendorBootToDir(srcPath, dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.removeProjectOutputRecord(canonDir)
		return bootimg.VendorBootUnpackResult{}, err
	}
	return res, nil
}

func (s *Service) smartUnpackF2FS(ctx context.Context, srcPath, parentDir string, nested bool) (f2fs.F2FSExtractResult, error) {
	base := inferPartitionLabelFromSource(srcPath)
	if base == "" {
		base = "f2fs"
	}
	var dir string
	var err error
	if nested {
		dir, err = createNamedSubDir(parentDir, base)
	} else {
		dir, err = createReadableDir(parentDir, "F2FS提取", base)
	}
	if err != nil {
		return f2fs.F2FSExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 F2FS 提取受管目录。", parentDir, err)
	}
	canonDir, cErr := canonicalDir(dir)
	if cErr != nil {
		canonDir = dir
	}
	if err := s.recordProjectOutput(canonDir); err != nil {
		_ = os.RemoveAll(dir)
		return f2fs.F2FSExtractResult{}, err
	}
	res, err := f2fs.ExtractF2FS(ctx, srcPath, dir, nil)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.removeProjectOutputRecord(canonDir)
		return f2fs.F2FSExtractResult{}, err
	}
	if rawReport, jErr := json.MarshalIndent(res, "", "  "); jErr == nil {
		_ = os.WriteFile(filepath.Join(dir, "f2fs-extract-report.json"), rawReport, 0o644)
	}
	return res, nil
}

func isSmartUnpackableFastbootMember(img fastboot.Image) bool {
	lower := strings.ToLower(strings.TrimSpace(img.Name))
	if lower == "super.img" {
		return true
	}
	if img.Filesystem == "ext4" || img.Filesystem == "erofs" {
		return true
	}
	stem := strings.TrimSuffix(lower, ".img")
	baseStem := strings.TrimSuffix(strings.TrimSuffix(stem, "_a"), "_b")
	switch baseStem {
	case "boot", "init_boot", "vendor_boot", "recovery", "cust", "mi_ext",
		"system", "vendor", "product", "odm", "system_ext":
		return true
	}
	if img.Sparse && !strings.Contains(lower, "vbmeta") && !strings.Contains(lower, "modem") {
		return true
	}
	return false
}

// UnpackFastbootSelection extracts selected (or smart-auto-picked) members from a previewed Xiaomi fastboot
// archive in one buffered pass and runs smart penetrating unpack on them.
func (s *Service) UnpackFastbootSelection(previewID string, members []string, penetrateSuper bool, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(preview.Images) == 0 {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包后再执行一键智能解包。", previewID))
	}
	if err := s.checkFirmwareHash(preview.Source, preview.SHA256); err != nil {
		return errResp[string](s.logger, "hashes", err)
	}

	var selected []fastboot.Image
	var required uint64
	if len(members) == 0 {
		for _, img := range preview.Images {
			if isSmartUnpackableFastbootMember(img) && img.Bytes > 0 && validFastbootProjectImageName(img) {
				selected = append(selected, img)
			}
		}
		if len(selected) == 0 {
			for _, img := range preview.Images {
				if img.Bytes > 0 && validFastbootProjectImageName(img) {
					selected = append(selected, img)
				}
			}
		}
		if len(selected) == 0 {
			return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "线刷包中未找到可提取的有效镜像。", previewID))
		}
		for _, img := range selected {
			if required > ^uint64(0)-uint64(img.Bytes) {
				return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "选中镜像总大小溢出。", img.Member))
			}
			required += uint64(img.Bytes)
		}
	} else {
		wanted := make(map[string]bool, len(members))
		for _, m := range members {
			if wanted[m] {
				return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "勾选的分区重复。", m))
			}
			wanted[m] = true
		}
		selected = make([]fastboot.Image, 0, len(members))
		for _, img := range preview.Images {
			if wanted[img.Member] {
				if img.Bytes <= 0 || !validFastbootProjectImageName(img) || required > ^uint64(0)-uint64(img.Bytes) {
					return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "分区名称或大小无法用于智能解包。", img.Member))
				}
				required += uint64(img.Bytes)
				selected = append(selected, img)
			}
		}
		if len(selected) != len(members) {
			return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "选择包含预览中找不到的分区。", previewID))
		}
	}

	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	title := fmt.Sprintf("线刷包智能解包 (%d 镜像) · %s", len(selected), filepath.Base(preview.Source))
	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := s.checkFirmwareHash(preview.Source, preview.SHA256); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建线刷包解包根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		if space, sErr := sysinfo.QueryDiskSpace(canonRoot); sErr == nil && required > space.FreeBytes {
			return nil, apperr.New(apperr.CodeInsufficientSpace, "所选输出目录的磁盘空间不足。", fmt.Sprintf("need=%d available=%d", required, space.FreeBytes))
		}
		dir, err := createReadableDir(canonRoot, "小米线刷包", romWorkspaceLabel(preview.Source))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建线刷包解包目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete && removeProjectOutput(dir) == nil {
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		imagesDir := filepath.Join(dir, wsDirRawImages)
		if err := os.MkdirAll(imagesDir, 0o755); err != nil {
			return nil, err
		}
		indexByMember := make(map[string]int, len(selected))
		for i, img := range selected {
			indexByMember[img.Member] = i
		}
		extractedPaths := make([]string, len(selected))
		usedNames := make(map[string]bool, len(selected))

		rep.Report(1, fmt.Sprintf("正在单趟流式提取 %d 个线刷包镜像", len(selected)))
		extractErr := fastboot.ExtractSelection(ctx, preview, selected, func(percent int) {
			rep.Report(1+0.44*float64(percent), fmt.Sprintf("正在单趟提取线刷包镜像 (%d%%)", percent))
		}, func(image fastboot.Image, body io.Reader) error {
			idx := indexByMember[image.Member]
			targetName := image.Name
			if usedNames[strings.ToLower(targetName)] {
				targetName = fmt.Sprintf("%02d_%s", idx+1, image.Name)
			}
			usedNames[strings.ToLower(targetName)] = true
			destFile := filepath.Join(imagesDir, targetName)
			out, err := os.OpenFile(destFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			bw := bufio.NewWriterSize(out, 4<<20)
			count, copyErr := io.Copy(bw, body)
			flushErr := bw.Flush()
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if flushErr != nil {
				return flushErr
			}
			if closeErr != nil {
				return closeErr
			}
			if count != image.Bytes {
				return apperr.New(apperr.CodeCorruptedInput, "提取的分区长度与包头不一致。", image.Member)
			}
			extractedPaths[idx] = destFile
			return nil
		})
		if extractErr != nil {
			return nil, extractErr
		}

		res, err := s.smartUnpackFileList(ctx, rep, "fastboot_archive", filepath.Base(preview.Source), dir, extractedPaths, penetrateSuper, canonRoot, 45, 55)
		if err != nil {
			return nil, err
		}
		complete = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}

// UnpackFastbootProjectBatch runs smart penetrating unpack over all available images of an imported fastboot project.
func (s *Service) UnpackFastbootProjectBatch(projectID string, penetrateSuper bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	record, err := s.readFastbootProject(projectID)
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	root, err := canonicalDir(record.Directory)
	if err != nil || pathIdentity(root) != pathIdentity(record.Directory) {
		return errResp[string](s.logger, "smart_unpack", apperr.Wrap(apperr.CodeContextMissing, "线刷包工程目录已移走或无法访问。", record.Directory, err))
	}
	status := describeFastbootProject(record)
	inputs := make([]string, 0, len(status.Images))
	for _, entry := range status.Images {
		if entry.Available {
			inputs = append(inputs, entry.Path)
		}
	}
	if len(inputs) == 0 {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeFileNotFound, "线刷包工程中没有可用的镜像文件。", projectID))
	}

	title := fmt.Sprintf("线刷包工程智能解包 (%d 镜像)", len(inputs))
	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.smartUnpackFileList(ctx, rep, "fastboot_project", filepath.Base(record.Directory), record.Directory, inputs, penetrateSuper, record.Directory, 0, 100)
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}

// ExtractAndUnpackPayload extracts selected (or all) partitions from payload.bin / OTA ZIP and runs smart unpack on them.
func (s *Service) ExtractAndUnpackPayload(inputPath string, partitions []string, outputRoot, xzToolPath string, penetrateSuper bool) Response[string] {
	return s.ExtractAndUnpackPayloadAllowIncremental(inputPath, partitions, outputRoot, xzToolPath, penetrateSuper, false)
}

// ExtractAndUnpackPayloadAllowIncremental extracts and smart-unpacks partitions from payload.bin / OTA ZIP,
// optionally continuing on user-confirmed incremental/delta payloads.
func (s *Service) ExtractAndUnpackPayloadAllowIncremental(inputPath string, partitions []string, outputRoot, xzToolPath string, penetrateSuper, allowIncremental bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanInput := strings.TrimSpace(inputPath)
	if cleanInput == "" {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "请先选择 payload.bin 或 OTA ZIP 文件。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	partsCopy := append([]string(nil), partitions...)
	xzTrimmed := strings.TrimSpace(xzToolPath)

	title := fmt.Sprintf("Payload 提取并智能解包 · %s", filepath.Base(cleanInput))
	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 Payload 解包根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(canonRoot, "Payload解包", romWorkspaceLabel(cleanInput))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 Payload 解包受管目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(outDir)
		if cErr != nil {
			canonDir = outDir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete && removeProjectOutput(outDir) == nil {
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		extractRep, err := payload.ExtractPartitions(ctx, cleanInput, partsCopy, outDir, payload.ExtractOptions{
			XZToolPath:       xzTrimmed,
			AllowIncremental: allowIncremental,
		}, func(pct float64, msg string) {
			rep.Report(pct*0.45, msg)
		})
		if err != nil {
			return nil, err
		}

		rawDir := filepath.Join(outDir, wsDirRawImages)
		legacyImagesDir := filepath.Join(outDir, "images")
		movedImages := os.Rename(legacyImagesDir, rawDir) == nil
		imgPaths := make([]string, 0, len(extractRep.Partitions))
		for _, p := range extractRep.Partitions {
			if strings.TrimSpace(p.OutputPath) != "" {
				if movedImages && pathIdentity(filepath.Dir(p.OutputPath)) == pathIdentity(legacyImagesDir) {
					imgPaths = append(imgPaths, filepath.Join(rawDir, filepath.Base(p.OutputPath)))
				} else {
					imgPaths = append(imgPaths, p.OutputPath)
				}
			}
		}

		res, err := s.smartUnpackFileList(ctx, rep, "payload", filepath.Base(cleanInput), outDir, imgPaths, penetrateSuper, canonRoot, 45, 55)
		if err != nil {
			return nil, err
		}
		complete = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}

// ExtractAndUnpackRemotePayload extracts selected partitions from a remote HTTP/HTTPS OTA URL and runs smart unpack on them.
func (s *Service) ExtractAndUnpackRemotePayload(req payload.RemoteExtractRequest, outputRoot string, penetrateSuper bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if strings.TrimSpace(req.URL) == "" {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "请提供远程 OTA ZIP 或 payload.bin 的 HTTP/HTTPS 链接。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = strings.TrimSpace(req.OutputDir)
	}
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	runReq := req

	title := "远程 Payload 提取并智能解包"
	if len(runReq.Partitions) > 0 {
		title = fmt.Sprintf("远程 Payload 提取并智能解包（%d 分区）", len(runReq.Partitions))
	}

	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程 Payload 解包根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(canonRoot, "Payload远程解包", romWorkspaceLabel(runReq.URL))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程 Payload 解包受管目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(outDir)
		if cErr != nil {
			canonDir = outDir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete && removeProjectOutput(outDir) == nil {
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		runReq.OutputDir = outDir
		remoteRes, err := payload.ExtractRemotePayload(ctx, runReq, func(pct float64, msg string) {
			rep.Report(pct*0.45, msg)
		})
		if err != nil {
			return nil, err
		}

		rawDir := filepath.Join(outDir, wsDirRawImages)
		legacyImagesDir := filepath.Join(outDir, "images")
		movedImages := os.Rename(legacyImagesDir, rawDir) == nil
		imgPaths := make([]string, 0, len(remoteRes.Partitions))
		for _, p := range remoteRes.Partitions {
			if strings.TrimSpace(p.OutputPath) != "" {
				if movedImages && pathIdentity(filepath.Dir(p.OutputPath)) == pathIdentity(legacyImagesDir) {
					imgPaths = append(imgPaths, filepath.Join(rawDir, filepath.Base(p.OutputPath)))
				} else {
					imgPaths = append(imgPaths, p.OutputPath)
				}
			}
		}

		res, err := s.smartUnpackFileList(ctx, rep, "remote_payload", runReq.URL, outDir, imgPaths, penetrateSuper, canonRoot, 45, 55)
		if err != nil {
			return nil, err
		}
		complete = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}

// SmartUnpackImages deduplicates existing image paths and runs smart penetrating unpack directly on them.
func (s *Service) SmartUnpackImages(sources []string, penetrateSuper bool, outputRoot string) Response[string] {
	cleanList := make([]string, 0, len(sources))
	seen := make(map[string]bool, len(sources))
	for _, raw := range sources {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		k := pathIdentity(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		cleanList = append(cleanList, p)
	}
	if len(cleanList) == 0 {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "请至少选择一个镜像文件。", ""))
	}

	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	sourceLabel := fmt.Sprintf("%d 个镜像文件", len(cleanList))
	if len(cleanList) == 1 {
		sourceLabel = filepath.Base(cleanList[0])
	}
	title := fmt.Sprintf("智能识别解包 · %s", sourceLabel)

	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建智能解包输出根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		return s.smartUnpackFileList(ctx, rep, "images", sourceLabel, canonRoot, cleanList, penetrateSuper, canonRoot, 0, 100)
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}

// RunSdatZipBatch converts multiple block-based sdat partitions from an OTA ZIP and optionally runs smart unpack on them.
func (s *Service) RunSdatZipBatch(zipPath string, partitions []string, brotliToolPath string, autoUnpack bool, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanZip := strings.TrimSpace(zipPath)
	if cleanZip == "" {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeInvalidPath, "请选择包含 sdat 分区的 OTA ZIP 包。", ""))
	}

	cleanParts := make([]string, 0, len(partitions))
	seen := make(map[string]bool)
	for _, raw := range partitions {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleanParts = append(cleanParts, p)
	}
	if len(cleanParts) == 0 {
		discovered, err := sdat.InspectZipSdatPartitions(cleanZip)
		if err != nil {
			return errResp[string](s.logger, "smart_unpack", err)
		}
		cleanParts = discovered
	}
	if len(cleanParts) == 0 {
		return errResp[string](s.logger, "smart_unpack", apperr.New(apperr.CodeUnsupportedFormat, "OTA ZIP 包中未发现可还原的 .transfer.list / .new.dat 分区。", cleanZip))
	}

	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	brotliTrimmed := strings.TrimSpace(brotliToolPath)

	title := fmt.Sprintf("sdat 批量还原 (%d 分区) · %s", len(cleanParts), filepath.Base(cleanZip))
	if autoUnpack {
		title = fmt.Sprintf("sdat 批量还原并智能解包 (%d 分区) · %s", len(cleanParts), filepath.Base(cleanZip))
	}

	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		startTime := time.Now()
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 sdat 批量还原根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(canonRoot, "sdat批量", romWorkspaceLabel(cleanZip))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 sdat 批量还原受管目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(outDir)
		if cErr != nil {
			canonDir = outDir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete && removeProjectOutput(outDir) == nil {
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		rawImagesDir := filepath.Join(outDir, wsDirRawImages)
		if err := os.MkdirAll(rawImagesDir, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 sdat 原始镜像子目录。", rawImagesDir, err)
		}

		convSpan := 100.0
		if autoUnpack {
			convSpan = 50.0
		}

		converted := make([]sdat.SdatToImgResult, 0, len(cleanParts))
		convertedPaths := make([]string, 0, len(cleanParts))
		failedConvItems := make([]SmartUnpackItem, 0)
		var totalBytes int64

		for idx, part := range cleanParts {
			if err := ctx.Err(); err != nil {
				return nil, apperr.Wrap(apperr.CodeTaskCancelled, "sdat 批量还原已取消。", part, err)
			}
			outImg := filepath.Join(rawImagesDir, sanitizeOutputImgName("", part))
			base := convSpan * float64(idx) / float64(len(cleanParts))
			span := convSpan / float64(len(cleanParts))
			convRes, convErr := sdat.ConvertSdatToImg(ctx, sdat.SdatToImgRequest{
				ZipPath:        cleanZip,
				Partition:      part,
				OutputPath:     outImg,
				BrotliToolPath: brotliTrimmed,
			}, func(subPct float64, msg string) {
				rep.Report(base+span*subPct/100.0, fmt.Sprintf("[%d/%d] %s · %s", idx+1, len(cleanParts), part, msg))
			})
			if convErr != nil {
				if ctx.Err() != nil {
					return nil, apperr.Wrap(apperr.CodeTaskCancelled, "sdat 批量还原已取消。", part, ctx.Err())
				}
				s.logger.LogError("smart_unpack", convErr)
				failedConvItems = append(failedConvItems, SmartUnpackItem{
					SourceName:    filepath.Base(outImg),
					SourcePath:    outImg,
					Role:          "filesystem",
					PartitionName: part,
					Status:        "failed",
					Message:       apperr.ToPublic(convErr).UserMessage,
				})
				continue
			}
			converted = append(converted, convRes)
			convertedPaths = append(convertedPaths, convRes.OutputPath)
			totalBytes += int64(convRes.OutputBytes)
		}

		if autoUnpack {
			res, err := s.smartUnpackFileList(ctx, rep, "sdat_zip", filepath.Base(cleanZip), outDir, convertedPaths, true, canonRoot, 50, 50)
			if err != nil {
				return nil, err
			}
			if len(failedConvItems) > 0 {
				res.Items = append(failedConvItems, res.Items...)
				tallySmartUnpackResult(&res)
			}
			complete = true
			return res, nil
		}

		items := make([]SmartUnpackItem, 0, len(converted)+len(failedConvItems))
		for _, conv := range converted {
			items = append(items, SmartUnpackItem{
				SourceName:    filepath.Base(conv.OutputPath),
				SourcePath:    conv.OutputPath,
				Role:          "filesystem",
				PartitionName: conv.Partition,
				SizeBytes:     int64(conv.OutputBytes),
				Status:        "extracted_only",
				Message:       fmt.Sprintf("已由 sdat2img 还原镜像（%d 块）", conv.BlocksWritten),
			})
		}
		items = append(items, failedConvItems...)
		res := SmartUnpackResult{
			Origin:      "sdat_zip",
			SourceLabel: filepath.Base(cleanZip),
			OutputDir:   outDir,
			Items:       items,
		}
		tallySmartUnpackResult(&res)
		if res.ExtractedCount == 0 && res.UnpackedCount == 0 && res.FailedCount > 0 {
			return res, apperr.New(apperr.CodeImageUnpackFailed, fmt.Sprintf("sdat 批量转换全部失败（成功 0 / 失败 %d），请检查压缩包完整性或 brotli 工具。", res.FailedCount), cleanZip)
		}
		writeWorkspaceGuide(outDir, res)
		rep.Report(100, fmt.Sprintf("sdat 批量还原完成：成功 %d / 失败 %d", res.ExtractedCount, res.FailedCount))
		s.logger.LogSpan(
			"smart_unpack",
			"sdat_zip:"+filepath.Base(cleanZip),
			startTime,
			totalBytes,
			fmt.Sprintf("total=%d extracted=%d failed=%d autoUnpack=false", res.Total, res.ExtractedCount, res.FailedCount),
		)
		complete = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "smart_unpack", err)
	}
	return okResp(id)
}
