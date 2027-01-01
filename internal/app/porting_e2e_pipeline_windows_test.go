//go:build windows

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func buildAVBHashDescriptorBytes(partition string, imageSize uint64, salt, digest []byte) []byte {
	size := (116 + len(partition) + len(salt) + len(digest) + 7) &^ 7
	desc := make([]byte, 16+size)
	binary.BigEndian.PutUint64(desc[0:], 2) // AVB_DESCRIPTOR_TAG_HASH
	binary.BigEndian.PutUint64(desc[8:], uint64(size))
	binary.BigEndian.PutUint64(desc[16:], imageSize)
	copy(desc[24:], "sha256")
	binary.BigEndian.PutUint32(desc[56:], uint32(len(partition)))
	binary.BigEndian.PutUint32(desc[60:], uint32(len(salt)))
	binary.BigEndian.PutUint32(desc[64:], uint32(len(digest)))
	pos := 132
	pos += copy(desc[pos:], partition)
	pos += copy(desc[pos:], salt)
	copy(desc[pos:], digest)
	return desc
}

func buildTestVBMetaWithHashes(t *testing.T, keyPath, keySHA string, parts map[string][]byte, outPath string) {
	t.Helper()
	salt := []byte{0x11, 0x22, 0x33, 0x44}
	var descs []byte
	for _, name := range []string{"boot", "system"} {
		data := parts[name]
		h := sha256.New()
		h.Write(salt)
		h.Write(data)
		descs = append(descs, buildAVBHashDescriptorBytes(name, uint64(len(data)), salt, h.Sum(nil))...)
	}
	auxLen := (len(descs) + 63) &^ 63
	raw := make([]byte, 256+auxLen)
	copy(raw[0:4], "AVB0")
	binary.BigEndian.PutUint32(raw[4:8], 1)
	binary.BigEndian.PutUint64(raw[20:28], uint64(auxLen))
	binary.BigEndian.PutUint64(raw[104:112], uint64(len(descs)))
	copy(raw[256:], descs)

	tmpUnsigned := outPath + ".unsigned"
	if err := os.WriteFile(tmpUnsigned, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpUnsigned)
	if _, err := avb.SignStandalone(context.Background(), tmpUnsigned, keyPath, keySHA, outPath, nil); err != nil {
		t.Fatalf("SignStandalone initial vbmeta failed: %v", err)
	}
}

func waitPortingE2ETask(t *testing.T, svc *Service, taskID string) taskqueue.TaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(taskID)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for E2E porting task %s", taskID)
	return taskqueue.TaskSnapshot{}
}

// TestBatch4DonorBasePortingEndToEndPipelineAndArtifactSelfCheck exercises the complete
// cross-brand porting flow inside OmniForge:
//   Donor + Base import -> Partition Decision -> File Patch + SELinux CIL Patch
//   -> Auto-repack modified EROFS system worktree -> Real lpmake super.img assembly
//   -> Real AVB vbmeta hash update & RSA-2048 signing -> Fastboot folder export
// And then independently verifies:
//   1. Exported super.img opens cleanly via superimage.Open & lpdumps.exe with expected partition list.
//   2. Extracted system_a from exported super.img unpacks cleanly and contains both the patched file
//      and the user-checked SELinux CIL rule (and excludes unchecked rules).
//   3. Extracted product_a matches donor product.img; vendor_a matches base vendor.img.
//   4. Exported vbmeta.img verifies RSA-2048 signature AND matches SHA-256 hashes of BOTH
//      exported boot.img and the repacked system_a extracted from super.img!
func TestBatch4DonorBasePortingEndToEndPipelineAndArtifactSelfCheck(t *testing.T) {
	ctx := context.Background()
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(ctx)

	toolsWorkDir := svc.settingsMgr.Get().Paths.ToolsWorkDir
	partTools, err := svc.tools.EnsurePartitionTools(toolsWorkDir)
	if err != nil {
		t.Fatalf("EnsurePartitionTools: %v", err)
	}

	donorDir := filepath.Join(tmp, "donor-coloros")
	baseDir := filepath.Join(tmp, "base-xiaomi")
	_ = os.MkdirAll(filepath.Join(donorDir, wsDirRawImages), 0o755)
	_ = os.MkdirAll(filepath.Join(baseDir, wsDirRawImages), 0o755)

	// 1. Build real EROFS donor/base partition images using embedded mkfs.erofs.exe.
	donorSystemImg := filepath.Join(donorDir, wsDirRawImages, "system.img")
	donorProductImg := filepath.Join(donorDir, wsDirRawImages, "product.img")
	baseSystemImg := filepath.Join(baseDir, wsDirRawImages, "system.img")
	baseProductImg := filepath.Join(baseDir, wsDirRawImages, "product.img")
	baseVendorImg := filepath.Join(baseDir, wsDirRawImages, "vendor.img")

	for _, imgP := range []string{donorSystemImg, donorProductImg, baseSystemImg, baseProductImg, baseVendorImg} {
		if _, err := svc.lab.GenerateSampleErofsImage(ctx, imgP, toolsWorkDir); err != nil {
			t.Fatalf("GenerateSampleErofsImage(%s): %v", imgP, err)
		}
	}
	// Unpack donor system.img into OmniForge standard workspace layout so Modify cards edit it directly!
	donorSysPartDir := filepath.Join(donorDir, wsDirPartitions, "system")
	donorSysWork := filepath.Join(donorSysPartDir, "work")
	donorSysCtx := filepath.Join(donorSysPartDir, "context")
	if _, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: donorSystemImg, WorkTreeDir: donorSysWork, ContextDir: donorSysCtx, ToolsWorkDir: toolsWorkDir, TempDir: donorSysPartDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage(donor system): %v", err)
	}
	// Seed donor plat_sepolicy.cil inside donor system worktree.
	cilPath := filepath.Join(donorSysWork, "etc", "selinux", "plat_sepolicy.cil")
	if err := os.MkdirAll(filepath.Dir(cilPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cilPath, []byte("(allow init rootfs (dir (read)))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Differentiate donor product.img from base product.img by unpacking, adding a marker, and repacking EROFS.
	donorProdPartDir := filepath.Join(donorDir, wsDirPartitions, "product")
	donorProdWork := filepath.Join(donorProdPartDir, "work")
	donorProdCtx := filepath.Join(donorProdPartDir, "context")
	if _, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: donorProductImg, WorkTreeDir: donorProdWork, ContextDir: donorProdCtx, ToolsWorkDir: toolsWorkDir, TempDir: donorProdPartDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage(donor product): %v", err)
	}
	_ = os.WriteFile(filepath.Join(donorProdWork, "donor_product_marker.txt"), []byte("DONOR_COLOROS_PRODUCT\n"), 0o644)
	donorProdRepacked := filepath.Join(donorProdPartDir, "product-repacked.img")
	if _, err := svc.lab.RepackProject(ctx, erofslab.ProjectRequest{
		WorkTreeDir: donorProdWork, ContextDir: donorProdCtx, OutputImagePath: donorProdRepacked, ToolsWorkDir: toolsWorkDir, OutputSparseMode: "raw",
	}, nil); err != nil {
		t.Fatalf("RepackProject(donor product): %v", err)
	}
	if err := os.Remove(donorProductImg); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(donorProdRepacked, donorProductImg); err != nil {
		t.Fatal(err)
	}
	// Differentiate base vendor.img with a base marker.
	baseVendPartDir := filepath.Join(baseDir, wsDirPartitions, "vendor")
	baseVendWork := filepath.Join(baseVendPartDir, "work")
	baseVendCtx := filepath.Join(baseVendPartDir, "context")
	if _, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: baseVendorImg, WorkTreeDir: baseVendWork, ContextDir: baseVendCtx, ToolsWorkDir: toolsWorkDir, TempDir: baseVendPartDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage(base vendor): %v", err)
	}
	_ = os.WriteFile(filepath.Join(baseVendWork, "base_vendor_marker.txt"), []byte("BASE_XIAOMI_VENDOR\n"), 0o644)
	baseVendRepacked := filepath.Join(baseVendPartDir, "vendor-repacked.img")
	if _, err := svc.lab.RepackProject(ctx, erofslab.ProjectRequest{
		WorkTreeDir: baseVendWork, ContextDir: baseVendCtx, OutputImagePath: baseVendRepacked, ToolsWorkDir: toolsWorkDir, OutputSparseMode: "raw",
	}, nil); err != nil {
		t.Fatalf("RepackProject(base vendor): %v", err)
	}
	if err := os.Remove(baseVendorImg); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(baseVendRepacked, baseVendorImg); err != nil {
		t.Fatal(err)
	}

	donorProdBytes, _ := os.ReadFile(donorProductImg)
	baseVendBytes, _ := os.ReadFile(baseVendorImg)
	baseSysBytes, _ := os.ReadFile(baseSystemImg)

	// 2. Build real base super.img via embedded lpmake.exe (system_a, product_a, vendor_a).
	// Use WorkDir=rawImagesDir and bare relative filenames (matching superimage.Repack)
	// so Win32/MinGW lpmake never trips on full Windows paths or cross-dir renames.
	rawImagesDir := filepath.Join(baseDir, wsDirRawImages)
	baseSuperImg := filepath.Join(rawImagesDir, "super.img")
	baseSysSt, err := os.Stat(baseSystemImg)
	if err != nil {
		t.Fatalf("stat base system.img: %v", err)
	}
	baseProdSt, err := os.Stat(baseProductImg)
	if err != nil {
		t.Fatalf("stat base product.img: %v", err)
	}
	baseVendSt, err := os.Stat(baseVendorImg)
	if err != nil {
		t.Fatalf("stat base vendor.img: %v", err)
	}
	lpmakeArgs := []string{
		"--metadata-size", "65536",
		"--metadata-slots", "2",
		"--block-size", "4096",
		"--super-name", "super",
		"--device", "super:33554432:1048576:0",
		"--group", "qti_dynamic_partitions_a:14680064",
		"--group", "qti_dynamic_partitions_b:14680064",
		"--partition", "system_a:readonly:" + formatUint64(uint64(baseSysSt.Size())) + ":qti_dynamic_partitions_a",
		"--partition", "product_a:readonly:" + formatUint64(uint64(baseProdSt.Size())) + ":qti_dynamic_partitions_a",
		"--partition", "vendor_a:readonly:" + formatUint64(uint64(baseVendSt.Size())) + ":qti_dynamic_partitions_a",
		"--image", "system_a=system.img",
		"--image", "product_a=product.img",
		"--image", "vendor_a=vendor.img",
		"--force-full-image",
		"--output", "super.img",
	}
	if lpRes, err := svc.runner.Run(ctx, executil.Request{BinaryPath: partTools.MakeExe, WorkDir: rawImagesDir, Args: lpmakeArgs}); err != nil {
		t.Fatalf("lpmake initial base super.img failed (sizes sys=%d prod=%d vend=%d): %s\noutput=%s",
			baseSysSt.Size(), baseProdSt.Size(), baseVendSt.Size(), apperr.AsError(err).LogSummary(), lpRes.CombinedOutput())
	}

	// 3. Build real base boot.img (v3) and RSA-2048 signed base vbmeta.img (with boot + system HashDescriptors).
	rd, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/system/bin/sh\necho base-boot\n")},
	}, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	bootRaw, err := (&bootimg.ParsedBoot{
		Info:    bootimg.BootInfo{HeaderVersion: 3, PageSize: 4096, Cmdline: "androidboot.hardware=qcom"},
		Kernel:  []byte("Linux version 6.1.0-base\x00" + strings.Repeat("K", 512)),
		Ramdisk: rd,
	}).Build(0)
	if err != nil {
		t.Fatal(err)
	}
	baseBootImg := filepath.Join(baseDir, wsDirRawImages, "boot.img")
	if err := os.WriteFile(baseBootImg, bootRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(tmp, "port-avb-key.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privKey)}), 0o600); err != nil {
		t.Fatal(err)
	}
	keyInfo, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved := svc.SaveAVBKey(keyPath, keyInfo.SHA256); !saved.OK {
		t.Fatalf("SaveAVBKey failed: %+v", saved.Error)
	}

	baseVBMetaImg := filepath.Join(baseDir, wsDirRawImages, "vbmeta.img")
	buildTestVBMetaWithHashes(t, keyPath, keyInfo.SHA256, map[string][]byte{
		"boot":   bootRaw,
		"system": baseSysBytes,
	}, baseVBMetaImg)

	// 4. Create Porting Kanban Board and configure the ENTIRE cross-brand chain!
	boardResp := svc.CreatePortingBoard("Xiaomi11-ColorOS17-E2E", string(porting.PortCrossBrand))
	if !boardResp.OK {
		t.Fatalf("CreatePortingBoard: %+v", boardResp.Error)
	}
	board := boardResp.Data

	cDonor := porting.NewCard(porting.CardInputDonor, porting.ColInput)
	cDonor.Config["sourcePath"] = donorDir
	cDonor.Config["role"] = "donor"

	cBase := porting.NewCard(porting.CardInputBase, porting.ColInput)
	cBase.Config["sourcePath"] = baseDir
	cBase.Config["role"] = "base"

	cParts := porting.NewCard(porting.CardDecisionPartitions, porting.ColDecision)
	cParts.Config["rows"] = []porting.PartitionDecisionRow{
		{Name: "system", InSuper: true, Action: "donor"},
		{Name: "product", InSuper: true, Action: "donor"},
		{Name: "vendor", InSuper: true, Action: "base"},
		{Name: "boot", InSuper: false, Action: "base"},
		{Name: "vbmeta", InSuper: false, Action: "base"},
	}

	patchSrc := filepath.Join(tmp, "external-port-patch.conf")
	if err := os.WriteFile(patchSrc, []byte("PORT_PATCH=COLOROS17_ON_VENUS\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cFilePatch := porting.NewCard(porting.CardModifyFilePatch, porting.ColModify)
	cFilePatch.Config["targetRoot"] = donorSysWork
	cFilePatch.Config["rules"] = []porting.FilePatchRule{
		{Op: "copy_external", SourcePath: patchSrc, TargetRel: "etc/port_patch.conf"},
	}

	// Parse a realistic avc: denied log and check ONLY the Camera HAL rule.
	avcExt := devicelog.ParseAVCDeniedText(strings.Join([]string{
		`[ 12.100] type=1400 audit(0.0:1): avc:  denied  { read } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0`,
		`[ 12.105] type=1400 audit(0.0:2): avc:  denied  { open } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0`,
		`12-31 12:00:13.000 500 500 W auditd: avc: denied { write } for scontext=u:r:untrusted_app:s0 tcontext=u:object_r:system_file:s0 tclass=file`,
	}, "\n"))
	var camRuleID string
	for _, r := range avcExt.Rules {
		if r.Category == devicelog.SELinuxCategoryCamera {
			camRuleID = r.ID
		}
	}
	cSELinux := porting.NewCard(porting.CardModifySELinux, porting.ColModify)
	cSELinux.Config["targetRoot"] = donorSysWork
	cSELinux.Config["targetPolicyRelPath"] = "etc/selinux/plat_sepolicy.cil"
	cSELinux.Config["avcRules"] = avcExt.Rules
	cSELinux.Config["avcSelectedIds"] = []string{camRuleID}

	cSuper := porting.NewCard(porting.CardOutputSuper, porting.ColOutput)
	cSuper.Config["superSourcePath"] = baseSuperImg
	cSuper.Config["sparseMode"] = "raw"
	cSuper.Config["allowResize"] = true

	cAVB := porting.NewCard(porting.CardOutputAVB, porting.ColOutput)
	cAVB.Config["sourcePath"] = baseVBMetaImg
	cAVB.Config["keyPath"] = keyPath
	cAVB.Config["keySha256"] = keyInfo.SHA256
	cAVB.Config["flags"] = "keep"

	exportParent := filepath.Join(tmp, "fastboot-export")
	cExport := porting.NewCard(porting.CardOutputExportFastboot, porting.ColOutput)
	cExport.Config["outputDir"] = exportParent

	board.Cards = []porting.Card{cDonor, cBase, cParts, cFilePatch, cSELinux, cSuper, cAVB, cExport}
	if resp := svc.SavePortingBoard(board); !resp.OK {
		t.Fatalf("SavePortingBoard: %+v", resp.Error)
	}

	// 5. Execute the entire board end-to-end!
	runResp := svc.RunPortingBoard(board.ID, "")
	if !runResp.OK {
		t.Fatalf("RunPortingBoard failed to submit: %+v", runResp.Error)
	}
	taskSnap := waitPortingE2ETask(t, svc, runResp.Data)
	if taskSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("E2E porting run failed: status=%s err=%+v", taskSnap.Status, taskSnap.PublicError)
	}

	finalBoard := svc.GetPortingBoard(board.ID).Data
	var fastbootDir string
	for _, c := range finalBoard.Cards {
		if c.Status != porting.StatusSucceeded {
			t.Fatalf("card %s (%s) did not succeed: status=%s lastRun=%+v", c.Title, c.Type, c.Status, c.LastRun)
		}
		if c.Type == porting.CardOutputExportFastboot && c.LastRun != nil && len(c.LastRun.OutputPaths) > 0 {
			fastbootDir = c.LastRun.OutputPaths[0]
		}
	}
	if fastbootDir == "" {
		t.Fatal("missing fastboot export output directory")
	}

	// 6. ARTIFACT SELF-CHECK A: Fastboot folder contents & script
	expSuper := filepath.Join(fastbootDir, "images", "super.img")
	expBoot := filepath.Join(fastbootDir, "images", "boot.img")
	expVBMeta := filepath.Join(fastbootDir, "images", "vbmeta.img")
	for _, p := range []string{
		expSuper,
		expBoot,
		expVBMeta,
		filepath.Join(fastbootDir, "flash_all.bat"),
		filepath.Join(fastbootDir, "flash_all.sh"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected exported artifact missing: %s (%v)", p, err)
		}
	}
	// Dynamic logical partitions must NOT be duplicated next to super.img.
	for _, dup := range []string{"system.img", "product.img", "vendor.img"} {
		if _, err := os.Stat(filepath.Join(fastbootDir, "images", dup)); !os.IsNotExist(err) {
			t.Fatalf("unexpected duplicate dynamic partition %s alongside super.img", dup)
		}
	}

	// 7. ARTIFACT SELF-CHECK B: Unpack exported super.img & verify partition list + contents!
	// Verify lpdumps.exe reads super.img cleanly (using WorkDir + relative filename like superimage.Repack).
	lpOut, err := svc.runner.Run(ctx, executil.Request{
		BinaryPath: partTools.DumpExe,
		WorkDir:    filepath.Dir(expSuper),
		Args:       []string{filepath.Base(expSuper)},
	})
	if err != nil {
		t.Fatalf("lpdumps.exe failed on exported super.img: %s\n%s", apperr.AsError(err).LogSummary(), lpOut.CombinedOutput())
	}
	for _, wantName := range []string{"system_a", "product_a", "vendor_a"} {
		if !strings.Contains(lpOut.Stdout, wantName) {
			t.Fatalf("lpdumps output missing expected partition %s:\n%s", wantName, lpOut.Stdout)
		}
	}

	openedSuper, err := superimage.Open(ctx, expSuper, 0)
	if err != nil {
		t.Fatalf("superimage.Open(exported super.img): %v", err)
	}
	defer openedSuper.Close()

	verifyDir := filepath.Join(tmp, "verify-unpacked-super")
	_ = os.MkdirAll(verifyDir, 0o755)
	extSystem := filepath.Join(verifyDir, "system_a.img")
	extProduct := filepath.Join(verifyDir, "product_a.img")
	extVendor := filepath.Join(verifyDir, "vendor_a.img")
	if _, err := openedSuper.Extract(ctx, "system_a", extSystem, nil); err != nil {
		t.Fatalf("super extract system_a failed: %v", err)
	}
	if _, err := openedSuper.Extract(ctx, "product_a", extProduct, nil); err != nil {
		t.Fatalf("super extract product_a failed: %v", err)
	}
	if _, err := openedSuper.Extract(ctx, "vendor_a", extVendor, nil); err != nil {
		t.Fatalf("super extract vendor_a failed: %v", err)
	}

	// Verify product_a == donor product.img and vendor_a == base vendor.img!
	gotProd, _ := os.ReadFile(extProduct)
	gotVend, _ := os.ReadFile(extVendor)
	if !bytes.Equal(gotProd, donorProdBytes) {
		t.Fatalf("super product_a does not match donor product.img (got=%d want=%d)", len(gotProd), len(donorProdBytes))
	}
	if !bytes.Equal(gotVend, baseVendBytes) {
		t.Fatalf("super vendor_a does not match base vendor.img (got=%d want=%d)", len(gotVend), len(baseVendBytes))
	}

	// Unpack extracted system_a.img via imgengine.UnpackImage and verify BOTH our file patch AND checked SELinux CIL rule!
	verifySysWork := filepath.Join(verifyDir, "system_a_work")
	verifySysCtx := filepath.Join(verifyDir, "system_a_ctx")
	if _, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: extSystem, WorkTreeDir: verifySysWork, ContextDir: verifySysCtx, ToolsWorkDir: toolsWorkDir, TempDir: verifyDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage(extracted system_a): %v", err)
	}
	gotPatchFile, err := os.ReadFile(filepath.Join(verifySysWork, "etc", "port_patch.conf"))
	if err != nil || !strings.Contains(string(gotPatchFile), "COLOROS17_ON_VENUS") {
		t.Fatalf("patched file missing inside super.img -> system_a: %q (%v)", string(gotPatchFile), err)
	}
	gotCIL, err := os.ReadFile(filepath.Join(verifySysWork, "etc", "selinux", "plat_sepolicy.cil"))
	if err != nil || !strings.Contains(string(gotCIL), "(allow hal_camera_default vendor_camera_prop (file (open read)))") {
		t.Fatalf("checked SELinux CIL rule missing inside super.img -> system_a: %q (%v)", string(gotCIL), err)
	}
	if strings.Contains(string(gotCIL), "untrusted_app") {
		t.Fatalf("unchecked SELinux rule leaked into super.img -> system_a:\n%s", string(gotCIL))
	}

	// 8. ARTIFACT SELF-CHECK C: Verify vbmeta.img RSA-2048 signature AND partition hashes against boot.img & system_a.img!
	vbInsp, err := avb.InspectImage(ctx, expVBMeta)
	if err != nil || vbInsp.Metadata == nil {
		t.Fatalf("avb.InspectImage(exported vbmeta.img) failed: %v", err)
	}
	if vbInsp.Metadata.SignatureStatus != "valid" || !strings.EqualFold(vbInsp.Metadata.PublicKeySHA256, keyInfo.SHA256) {
		t.Fatalf("exported vbmeta signature invalid or key mismatch: %+v", vbInsp.Metadata)
	}
	var bootDesc, sysDesc *avb.HashDescriptor
	for _, d := range vbInsp.Metadata.Descriptors {
		if d.Hash != nil {
			if d.Partition == "boot" {
				bootDesc = d.Hash
			} else if d.Partition == "system" {
				sysDesc = d.Hash
			}
		}
	}
	if bootDesc == nil || sysDesc == nil {
		t.Fatalf("expected both boot and system HashDescriptors in exported vbmeta, got %+v", vbInsp.Metadata.Descriptors)
	}
	checkPartitionAVBHash := func(partName, imgPath string, spec avb.HashDescriptor) {
		t.Helper()
		f, err := os.Open(imgPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		res, err := avb.CheckHashes(ctx, f, st.Size(), []avb.HashDescriptor{spec})
		if err != nil || len(res) != 1 || res[0].Status != "match" {
			t.Fatalf("vbmeta hash mismatch for %s (%s): res=%+v err=%v", partName, imgPath, res, err)
		}
	}
	checkPartitionAVBHash("boot", expBoot, *bootDesc)
	checkPartitionAVBHash("system", extSystem, *sysDesc)

	// Log concise evidence summary for audit trail
	superBytes, _ := os.ReadFile(expSuper)
	superSum := sha256.Sum256(superBytes)
	t.Logf("E2E PASS: fastboot=%s super=%d bytes (sha256=%s) vbmeta_key=%s",
		fastbootDir, len(superBytes), hex.EncodeToString(superSum[:8]), keyInfo.SHA256[:16])
}

func formatUint64(v uint64) string {
	return string(bytes.TrimLeft([]byte(fmtUint64(v)), ""))
}

func fmtUint64(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
