package semantic

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// BootAnimBuildRequest configures building a standard STORE-only bootanimation.zip from GIF or PNG/JPEG frames (C3).
type BootAnimBuildRequest struct {
	SourcePaths []string `json:"sourcePaths"` // 1 animated GIF or N PNG/JPEG frames
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	FPS         int      `json:"fps"`
	LoopForever bool     `json:"loopForever"`
	OutputDir   string   `json:"outputDir"`
	FileName    string   `json:"fileName,omitempty"`
}

// BootAnimBuildResult reports the created bootanimation.zip (strictly zip.Store, method 0).
type BootAnimBuildResult struct {
	ZipPath    string `json:"zipPath"`
	OutputDir  string `json:"outputDir"`
	ZipBytes   int64  `json:"zipBytes"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	FPS        int    `json:"fps"`
	FrameCount int    `json:"frameCount"`
	Summary    string `json:"summary"`
}

// BuildBootAnimationZIP packs an animated GIF (with full RGBA canvas compositing + disposal handling)
// or sequence of PNG/JPEG images into a strictly uncompressed (zip.Store) Android bootanimation.zip
// with desc.txt + part0/00001.png... (C3).
func BuildBootAnimationZIP(req BootAnimBuildRequest) (BootAnimBuildResult, error) {
	if len(req.SourcePaths) == 0 {
		return BootAnimBuildResult{}, apperr.New(apperr.CodeInvalidPath, "请至少选择 1 个 GIF 动图或多张 PNG/JPG 帧图。", "")
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return BootAnimBuildResult{}, apperr.New(apperr.CodeInvalidPath, "生成开机动画需要指定输出目录。", "")
	}
	if req.FPS <= 0 || req.FPS > 120 {
		req.FPS = 30
	}
	if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
		return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建输出目录。", req.OutputDir, err)
	}

	// Sanitize FileName strictly to prevent path traversal outside req.OutputDir
	fname := strings.TrimSpace(req.FileName)
	if fname != "" {
		fname = filepath.Base(strings.ReplaceAll(fname, "\\", "/"))
		if fname == "." || fname == ".." || strings.Contains(fname, "..") {
			return BootAnimBuildResult{}, apperr.New(apperr.CodeInvalidPath, "无效的输出文件名。", req.FileName)
		}
	} else {
		fname = fmt.Sprintf("bootanimation_%s.zip", time.Now().Format("20060102_150405"))
	}
	if !strings.HasSuffix(strings.ToLower(fname), ".zip") {
		fname += ".zip"
	}

	// Copy and sort multi-image sequences lexicographically so Windows multi-select order never scrambles frames
	sources := append([]string(nil), req.SourcePaths...)
	if len(sources) > 1 {
		slices.SortFunc(sources, func(a, b string) int {
			return strings.Compare(strings.ToLower(filepath.Base(a)), strings.ToLower(filepath.Base(b)))
		})
	}

	// Stream frames straight into a STORE-only ZIP to avoid OOM on large frame sequences.
	// Android bootanimation reads desc.txt anywhere in the ZIP, so writing part0/*.png first and desc.txt last
	// lets us know final width/height without buffering all PNGs in RAM.
	f, outZip, _, err := sysinfo.ReserveUniqueFile(filepath.Join(req.OutputDir, fname), 0o644)
	if err != nil {
		return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建开机动画 ZIP 文件。", filepath.Join(req.OutputDir, fname), err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(outZip)
		}
	}()

	zw := zip.NewWriter(f)
	now := time.Now()
	const maxFrames = 600
	frameCount := 0
	truncated := false
	width, height := req.Width, req.Height

	writeStoreEntry := func(name string, payload []byte) error {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Store, // Strictly uncompressed (method 0) required by Android bootanimation!
			Modified: now,
		}
		w, wErr := zw.CreateHeader(hdr)
		if wErr != nil {
			return wErr
		}
		_, wErr = w.Write(payload)
		return wErr
	}

	var buf bytes.Buffer
	for _, sp := range sources {
		if frameCount >= maxFrames {
			truncated = true
			break
		}
		const maxSourceImageBytes int64 = 64 << 20 // 64 MiB cap per source GIF/PNG/JPG before loading into RAM
		if st, sErr := os.Stat(sp); sErr != nil {
			_ = zw.Close()
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取素材文件。", sp, sErr)
		} else if st.Size() > maxSourceImageBytes {
			_ = zw.Close()
			return BootAnimBuildResult{}, apperr.New(apperr.CodeCorruptedInput, "素材文件体积超过 64 MiB 安全上限，已拒绝加载。", sp)
		}
		raw, rErr := os.ReadFile(sp)
		if rErr != nil {
			_ = zw.Close()
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取素材文件。", sp, rErr)
		}
		if strings.HasSuffix(strings.ToLower(sp), ".gif") {
			if vErr := validateGIFBeforeDecode(raw, 4096, 12_000_000, maxFrames); vErr != nil {
				_ = zw.Close()
				return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, vErr.Error(), sp, vErr)
			}
			gCfg, gCfgErr := gif.DecodeConfig(bytes.NewReader(raw))
			if gCfgErr != nil || gCfg.Width <= 0 || gCfg.Height <= 0 || gCfg.Width > 4096 || gCfg.Height > 4096 || int64(gCfg.Width)*int64(gCfg.Height) > 12_000_000 {
				_ = zw.Close()
				return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "GIF 尺寸异常或超出安全上限（最大 4096×4096）。", sp, gCfgErr)
			}
			g, gErr := gif.DecodeAll(bytes.NewReader(raw))
			if gErr != nil || len(g.Image) == 0 {
				_ = zw.Close()
				return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法解码 GIF 动图帧。", sp, gErr)
			}
			cw, ch := g.Config.Width, g.Config.Height
			if cw <= 0 || ch <= 0 {
				b := g.Image[0].Bounds()
				cw, ch = b.Dx(), b.Dy()
			}
			if width <= 0 || height <= 0 {
				width, height = cw, ch
			}

			// Proper GIF canvas compositing with DisposalBackground & DisposalPrevious support
			canvas := image.NewRGBA(image.Rect(0, 0, cw, ch))
			var prevCanvas *image.RGBA

			for idx, palImg := range g.Image {
				if frameCount >= maxFrames {
					truncated = true
					break
				}
				disposal := byte(gif.DisposalNone)
				if idx < len(g.Disposal) {
					disposal = g.Disposal[idx]
				}
				if disposal == gif.DisposalPrevious {
					prevCanvas = image.NewRGBA(canvas.Bounds())
					copy(prevCanvas.Pix, canvas.Pix)
				}
				draw.Draw(canvas, palImg.Bounds(), palImg, palImg.Bounds().Min, draw.Over)

				buf.Reset()
				if encErr := png.Encode(&buf, canvas); encErr != nil {
					_ = zw.Close()
					return BootAnimBuildResult{}, encErr
				}
				frameCount++
				if wErr := writeStoreEntry(fmt.Sprintf("part0/%05d.png", frameCount), buf.Bytes()); wErr != nil {
					_ = zw.Close()
					return BootAnimBuildResult{}, wErr
				}

				switch disposal {
				case gif.DisposalBackground:
					draw.Draw(canvas, palImg.Bounds(), image.Transparent, image.Point{}, draw.Src)
				case gif.DisposalPrevious:
					if prevCanvas != nil {
						copy(canvas.Pix, prevCanvas.Pix)
					}
				}
			}
			continue
		}

		imgCfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(raw))
		if cfgErr != nil || imgCfg.Width <= 0 || imgCfg.Height <= 0 || imgCfg.Width > 4096 || imgCfg.Height > 4096 || int64(imgCfg.Width)*int64(imgCfg.Height) > 12_000_000 {
			_ = zw.Close()
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "图片尺寸异常或超出安全上限（最大 4096×4096）。", sp, cfgErr)
		}
		img, _, decErr := image.Decode(bytes.NewReader(raw))
		if decErr != nil {
			_ = zw.Close()
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "不支持的图片格式（请使用 PNG / JPG / GIF）。", sp, decErr)
		}
		if width <= 0 || height <= 0 {
			b := img.Bounds()
			width = b.Dx()
			height = b.Dy()
		}
		buf.Reset()
		if encErr := png.Encode(&buf, img); encErr != nil {
			_ = zw.Close()
			return BootAnimBuildResult{}, encErr
		}
		frameCount++
		if wErr := writeStoreEntry(fmt.Sprintf("part0/%05d.png", frameCount), buf.Bytes()); wErr != nil {
			_ = zw.Close()
			return BootAnimBuildResult{}, wErr
		}
	}

	if frameCount == 0 {
		_ = zw.Close()
		return BootAnimBuildResult{}, apperr.New(apperr.CodeCorruptedInput, "未解析到任何有效动画帧。", "")
	}
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 2400
	}

	loopCount := 1
	if req.LoopForever {
		loopCount = 0
	}
	descTxt := fmt.Sprintf("%d %d %d\np %d 0 part0\n", width, height, req.FPS, loopCount)
	if wErr := writeStoreEntry("desc.txt", []byte(descTxt)); wErr != nil {
		_ = zw.Close()
		return BootAnimBuildResult{}, wErr
	}

	if err := zw.Close(); err != nil {
		return BootAnimBuildResult{}, err
	}
	if err := f.Close(); err != nil {
		return BootAnimBuildResult{}, err
	}
	cleanup = false

	st, sErr := os.Stat(outZip)
	if sErr != nil {
		return BootAnimBuildResult{}, sErr
	}
	truncNote := ""
	if truncated {
		truncNote = "（超出 600 帧上限，已自动截断至前 600 帧）"
	}
	return BootAnimBuildResult{
		ZipPath:    outZip,
		OutputDir:  filepath.Dir(outZip),
		ZipBytes:   st.Size(),
		Width:      width,
		Height:     height,
		FPS:        req.FPS,
		FrameCount: frameCount,
		Summary: fmt.Sprintf("已生成标准 STORE 无压缩 bootanimation.zip（%dx%d @ %dfps，共 %d 帧，%s）%s",
			width, height, req.FPS, frameCount, sysinfo.FormatBytesHuman(uint64(st.Size())), truncNote),
	}, nil
}

// maxGIFTotalPixels caps cumulative decoded pixels across all frames of an animated GIF
// before gif.DecodeAll allocates paletted frame buffers (~1 byte/pixel + compositing),
// preventing multi-frame OOM bombs (e.g., 600 frames × 4096×2048). Overridable in tests.
var maxGIFTotalPixels int64 = 256_000_000

// validateGIFBeforeDecode scans the GIF binary structure (Logical Screen Descriptor and every
// Image Descriptor) with zero pixel allocation to reject crafted oversized frames, frame-count
// bombs, or cumulative multi-frame pixel bombs before gif.DecodeAll allocates frame buffers.
func validateGIFBeforeDecode(raw []byte, maxDim int, maxPixels int64, maxFrameCap int) error {
	if len(raw) < 13 {
		return fmt.Errorf("GIF 文件头不完整（长度 %d）", len(raw))
	}
	sig := string(raw[:6])
	if sig != "GIF87a" && sig != "GIF89a" {
		return fmt.Errorf("无效的 GIF 文件魔数：%q", sig)
	}
	screenW := int(binary.LittleEndian.Uint16(raw[6:8]))
	screenH := int(binary.LittleEndian.Uint16(raw[8:10]))
	if screenW <= 0 || screenH <= 0 || screenW > maxDim || screenH > maxDim || int64(screenW)*int64(screenH) > maxPixels {
		return fmt.Errorf("GIF 逻辑屏尺寸异常或超出安全上限（%dx%d，最大 %dx%d）", screenW, screenH, maxDim, maxDim)
	}
	pos := 13
	packed := raw[10]
	if packed&0x80 != 0 {
		gctEntries := 1 << ((packed & 0x07) + 1)
		pos += 3 * gctEntries
		if pos > len(raw) {
			return fmt.Errorf("GIF 全局调色板越界")
		}
	}

	skipSubBlocks := func() error {
		for {
			if pos >= len(raw) {
				return fmt.Errorf("GIF 子块意外截断")
			}
			sz := int(raw[pos])
			pos++
			if sz == 0 {
				return nil
			}
			if pos+sz > len(raw) {
				return fmt.Errorf("GIF 子块长度越界")
			}
			pos += sz
		}
	}

	frames := 0
	var totalPixels int64
	totalCap := maxGIFTotalPixels
	if totalCap <= 0 {
		totalCap = 256_000_000
	}
	for pos < len(raw) {
		introducer := raw[pos]
		pos++
		switch introducer {
		case 0x3B: // Trailer
			if frames == 0 {
				return fmt.Errorf("GIF 中不包含任何图像帧")
			}
			return nil
		case 0x21: // Extension block
			if pos >= len(raw) {
				return fmt.Errorf("GIF 扩展块意外截断")
			}
			pos++ // extension label
			if err := skipSubBlocks(); err != nil {
				return err
			}
		case 0x2C: // Image Descriptor
			if pos+9 > len(raw) {
				return fmt.Errorf("GIF 图像描述符意外截断")
			}
			frameW := int(binary.LittleEndian.Uint16(raw[pos+4 : pos+6]))
			frameH := int(binary.LittleEndian.Uint16(raw[pos+6 : pos+8]))
			imgPacked := raw[pos+8]
			pos += 9
			framePixels := int64(frameW) * int64(frameH)
			if frameW <= 0 || frameH <= 0 || frameW > maxDim || frameH > maxDim || framePixels > maxPixels {
				return fmt.Errorf("GIF 第 %d 帧尺寸异常或超出安全上限（%dx%d，最大 %dx%d）", frames+1, frameW, frameH, maxDim, maxDim)
			}
			frames++
			if frames > maxFrameCap {
				return fmt.Errorf("GIF 帧数超出安全上限（最大 %d 帧）", maxFrameCap)
			}
			if totalPixels > totalCap-framePixels {
				return fmt.Errorf("GIF 累计总像素超出安全上限（第 %d 帧累计超过 %d 像素，已拒绝解码以防 OOM）", frames, totalCap)
			}
			totalPixels += framePixels
			if imgPacked&0x80 != 0 {
				lctEntries := 1 << ((imgPacked & 0x07) + 1)
				pos += 3 * lctEntries
				if pos > len(raw) {
					return fmt.Errorf("GIF 局部调色板越界")
				}
			}
			if pos >= len(raw) {
				return fmt.Errorf("GIF 帧数据缺少 LZW 最小码长")
			}
			pos++ // LZW minimum code size
			if err := skipSubBlocks(); err != nil {
				return err
			}
		case 0x00:
			// Tolerate stray zero padding bytes between blocks.
			continue
		default:
			return fmt.Errorf("GIF 包含未知块标识 0x%02x", introducer)
		}
	}
	if frames == 0 {
		return fmt.Errorf("GIF 中不包含任何图像帧")
	}
	return nil
}
