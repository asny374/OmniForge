package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func waitAppTask(t *testing.T, svc *Service, taskID string) taskqueue.TaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(taskID)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for task %s", taskID)
	return taskqueue.TaskSnapshot{}
}

func TestPresetsBatch1And2ExecutionFailurePathsAndRollback(t *testing.T) {
	ctx := context.Background()
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	svc, err := NewService(filepath.Join(tmp, "OmniForge_Data"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(ctx)

	// Verify ListPortingPresets exposes all 41 independent presets.
	listResp := svc.ListPortingPresets()
	if !listResp.OK || len(listResp.Data) != 41 {
		t.Fatalf("ListPortingPresets: ok=%v len=%d", listResp.OK, len(listResp.Data))
	}

	// Build donor + base sample directories.
	donor := filepath.Join(tmp, "donor")
	base := filepath.Join(tmp, "base")
	_ = os.MkdirAll(filepath.Join(donor, "etc", "vintf"), 0o755)
	_ = os.MkdirAll(filepath.Join(base, "etc", "vintf"), 0o755)
	_ = os.MkdirAll(filepath.Join(base, "etc"), 0o755)
	_ = os.WriteFile(filepath.Join(donor, "etc", "vintf", "manifest.xml"),
		[]byte("<manifest version=\"1.0\"><hal format=\"aidl\"><name>android.hardware.radio.telephony</name><version>2</version></hal></manifest>"), 0o644)
	_ = os.WriteFile(filepath.Join(base, "etc", "vintf", "manifest.xml"),
		[]byte("<manifest version=\"1.0\"><hal format=\"aidl\"><name>android.hardware.radio.telephony</name><version>1</version></hal></manifest>"), 0o644)
	// fstab with EROFS /system but NO ext4 fallback row (H3 test).
	_ = os.WriteFile(filepath.Join(base, "etc", "fstab.qcom"),
		[]byte("system /system erofs ro wait,logical,first_stage_mount\nvendor /vendor erofs ro wait\nvendor /vendor ext4 ro wait\n"), 0o644)

	// 1. Test C4 (read-only VINTF check) & H3 (fstab EROFS ext4 fallback check) via ApplyPortingPresetsToBoard.
	board := svc.CreatePortingBoard("presets-e2e-unit", string(porting.PortCrossBrand)).Data
	cDonor := porting.NewCard(porting.CardInputDonor, porting.ColInput)
	cDonor.Config["sourcePath"] = donor
	cBase := porting.NewCard(porting.CardInputBase, porting.ColInput)
	cBase.Config["sourcePath"] = base
	board.Cards = []porting.Card{cDonor, cBase}
	if r := svc.SavePortingBoard(board); !r.OK {
		t.Fatal(r.Error)
	}
	applied := svc.ApplyPortingPresetsToBoard(board.ID, []string{"C4", "H3"})
	if !applied.OK || len(applied.Data.InsertedCardIDs) != 2 {
		t.Fatalf("ApplyPortingPresetsToBoard: %+v", applied)
	}
	runResp := svc.RunPortingBoard(board.ID, "")
	if !runResp.OK {
		t.Fatalf("RunPortingBoard: %+v", runResp.Error)
	}
	snap := waitAppTask(t, svc, runResp.Data)
	if snap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected C4+H3 run to succeed, got %s err=%+v", snap.Status, snap.PublicError)
	}
	after := svc.GetPortingBoard(board.ID).Data
	var c4Card, h3Card *porting.Card
	for i := range after.Cards {
		if after.Cards[i].Type == porting.CardModifyVintf {
			c4Card = &after.Cards[i]
		}
		if after.Cards[i].Type == porting.CardModifyFstab {
			h3Card = &after.Cards[i]
		}
	}
	if c4Card == nil || c4Card.LastRun == nil || !strings.Contains(c4Card.LastRun.Summary, "telephony") || len(c4Card.LastRun.ChangedFiles) != 0 {
		t.Fatalf("C4 should report telephony side-by-side without modifying files: %+v", c4Card)
	}
	if h3Card == nil || h3Card.LastRun == nil || !strings.Contains(h3Card.LastRun.Summary, "/system") || strings.Contains(h3Card.LastRun.Summary, "/vendor") {
		t.Fatalf("H3 should report missing ext4 fallback for /system only: %+v", h3Card)
	}

	// 2. Test N2 (secilc missing -> unverified, never fake verified) & N3 (legacy inlineRules rejected).
	cilPath := filepath.Join(base, "etc", "selinux", "plat_sepolicy.cil")
	_ = os.MkdirAll(filepath.Dir(cilPath), 0o755)
	_ = os.WriteFile(cilPath, []byte("(allow init rootfs (dir (read)))\n"), 0o644)
	secRes := svc.VerifySELinuxPolicyWithSecilc(base, "etc/selinux/plat_sepolicy.cil")
	if !secRes.OK || secRes.Data.Verified {
		t.Fatalf("expected VerifySELinuxPolicyWithSecilc to report Verified=false when secilc is absent: %+v", secRes)
	}
	if !strings.Contains(secRes.Data.Message, "未找到") && !strings.Contains(secRes.Data.Message, "未执行") {
		t.Fatalf("expected explicit unverified message when secilc missing: %+v", secRes.Data)
	}

	// Legacy inlineRules must be rejected instead of silently dumping a .te file.
	bSE := svc.CreatePortingBoard("selinux-n3", string(porting.PortBlank)).Data
	cSE := porting.NewCard(porting.CardModifySELinux, porting.ColModify)
	cSE.Config["targetRoot"] = base
	cSE.Config["inlineRules"] = "allow foo bar:file read;"
	bSE.Cards = []porting.Card{cSE}
	svc.SavePortingBoard(bSE)
	seRun := svc.RunPortingCard(bSE.ID, cSE.ID)
	if !seRun.OK {
		t.Fatalf("RunPortingCard(inlineRules) submit failed: %+v", seRun.Error)
	}
	if st := waitAppTask(t, svc, seRun.Data); st.Status != taskqueue.StatusFailed {
		t.Fatalf("expected legacy inlineRules to fail cleanly, got %s", st.Status)
	}

	// 3. Test N14 / I3 (export-stage 5-image replacement: fails when 1 image missing; succeeds when all 5 present) & A5 (onlyPartitions + wipeData).
	imgsDir := filepath.Join(tmp, "raw_imgs")
	oldDir := filepath.Join(tmp, "old_pkg")
	_ = os.MkdirAll(imgsDir, 0o755)
	_ = os.MkdirAll(oldDir, 0o755)
	fiveNames := []string{"xbl.img", "abl.img", "xbl_config.img", "xbl_ramdump.img", "engineering_cdt.img"}
	for _, n := range append([]string{"super.img", "vbmeta_system.img"}, fiveNames...) {
		_ = os.WriteFile(filepath.Join(imgsDir, n), []byte("NEW_"+n), 0o644)
	}
	// Put only 4 of 5 in oldDir first -> MUST fail explicitly naming engineering_cdt.img!
	for _, n := range fiveNames[:4] {
		_ = os.WriteFile(filepath.Join(oldDir, n), []byte("OLD_"+n), 0o644)
	}
	bI3 := svc.CreatePortingBoard("i3-test", string(porting.PortBlank)).Data
	cI3 := porting.NewCard(porting.CardOutputExportFastboot, porting.ColOutput)
	cI3.Config["imagePaths"] = []string{
		filepath.Join(imgsDir, "super.img"),
		filepath.Join(imgsDir, "xbl.img"),
		filepath.Join(imgsDir, "abl.img"),
		filepath.Join(imgsDir, "xbl_config.img"),
		filepath.Join(imgsDir, "xbl_ramdump.img"),
		filepath.Join(imgsDir, "engineering_cdt.img"),
	}
	cI3.Config["outputDir"] = filepath.Join(tmp, "exports")
	cI3.Config["replaceImagesDir"] = oldDir
	cI3.Config["replaceImageNames"] = fiveNames
	bI3.Cards = []porting.Card{cI3}
	svc.SavePortingBoard(bI3)
	rFail := waitAppTask(t, svc, svc.RunPortingCard(bI3.ID, cI3.ID).Data)
	if rFail.Status != taskqueue.StatusFailed || rFail.PublicError == nil || !strings.Contains(rFail.PublicError.UserMessage, "engineering_cdt.img") {
		t.Fatalf("expected I3 missing 1 of 5 images to fail naming engineering_cdt.img, got %+v", rFail)
	}
	// Now supply the 5th image -> MUST succeed and exported images/ must contain OLD_* bytes!
	_ = os.WriteFile(filepath.Join(oldDir, "engineering_cdt.img"), []byte("OLD_engineering_cdt.img"), 0o644)
	rOk := waitAppTask(t, svc, svc.RunPortingCard(bI3.ID, cI3.ID).Data)
	if rOk.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected I3 with all 5 images to succeed, got %+v", rOk)
	}
	expDir := svc.GetPortingBoard(bI3.ID).Data.Cards[0].LastRun.OutputPaths[0]
	for _, n := range fiveNames {
		got, err := os.ReadFile(filepath.Join(expDir, "images", n))
		if err != nil || string(got) != "OLD_"+n {
			t.Fatalf("exported %s not replaced: got=%q err=%v", n, string(got), err)
		}
	}

	// Test A5: onlyPartitions + wipeData -> exports ONLY super + vbmeta_system and script contains fastboot -w!
	bA5 := svc.CreatePortingBoard("a5-test", string(porting.PortCrossBrand)).Data
	cA5 := porting.NewCard(porting.CardOutputExportFastboot, porting.ColOutput)
	cA5.Config["imagePaths"] = []string{
		filepath.Join(imgsDir, "super.img"),
		filepath.Join(imgsDir, "vbmeta_system.img"),
		filepath.Join(imgsDir, "xbl.img"),
	}
	cA5.Config["onlyPartitions"] = []string{"super", "vbmeta_system"}
	cA5.Config["wipeData"] = true
	cA5.Config["outputDir"] = filepath.Join(tmp, "exports-a5")
	bA5.Cards = []porting.Card{cA5}
	svc.SavePortingBoard(bA5)
	if st := waitAppTask(t, svc, svc.RunPortingCard(bA5.ID, cA5.ID).Data); st.Status != taskqueue.StatusSucceeded {
		t.Fatalf("A5 export failed: %+v", st.PublicError)
	}
	a5Dir := svc.GetPortingBoard(bA5.ID).Data.Cards[0].LastRun.OutputPaths[0]
	if _, err := os.Stat(filepath.Join(a5Dir, "images", "xbl.img")); !os.IsNotExist(err) {
		t.Fatal("A5 export should exclude partitions outside onlyPartitions")
	}
	batText, _ := os.ReadFile(filepath.Join(a5Dir, "flash_all.bat"))
	if !strings.Contains(string(batText), "fastboot -w") || !strings.Contains(string(batText), "super.img") || !strings.Contains(string(batText), "vbmeta_system.img") {
		t.Fatalf("A5 flash_all.bat missing expected commands:\n%s", string(batText))
	}

	// 4. Test F2 (boot AVB hash footer signing + missing partitionSize error) & N4 (AVB unsynced chain/hashtree listed explicitly).
	privKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyPath := filepath.Join(tmp, "test-avb.pem")
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privKey)}), 0o600)
	keyInfo, _ := avb.InspectSigningKey(keyPath)
	rawBoot := filepath.Join(tmp, "raw_boot.img")
	_ = os.WriteFile(rawBoot, bytes.Repeat([]byte("BOOT"), 2048), 0o644) // 8192 bytes

	// F2 without partitionSize must fail explicitly.
	bF2 := svc.CreatePortingBoard("f2-test", string(porting.PortBlank)).Data
	cF2 := porting.NewCard(porting.CardOutputAVB, porting.ColOutput)
	cF2.Config["mode"] = "boot_hash_footer"
	cF2.Config["sourcePath"] = rawBoot
	cF2.Config["keyPath"] = keyPath
	cF2.Config["keySha256"] = keyInfo.SHA256
	cF2.Config["partitionSize"] = 0
	bF2.Cards = []porting.Card{cF2}
	svc.SavePortingBoard(bF2)
	if st := waitAppTask(t, svc, svc.RunPortingCard(bF2.ID, cF2.ID).Data); st.Status != taskqueue.StatusFailed {
		t.Fatalf("expected F2 with partitionSize=0 to fail, got %s", st.Status)
	}
	// F2 with explicit partitionSize=65536 + boot props must sign and verify cleanly.
	bF2 = svc.GetPortingBoard(bF2.ID).Data
	bF2.Cards[0].Config["partitionSize"] = 65536
	bF2.Cards[0].Config["preserveBootProps"] = true
	bF2.Cards[0].Config["bootOsVersion"] = "15.0.0"
	bF2.Cards[0].Config["bootSecurityPatch"] = "2026-01-05"
	if saved := svc.SavePortingBoard(bF2); !saved.OK {
		t.Fatalf("SavePortingBoard(bF2): %+v", saved.Error)
	}
	if st := waitAppTask(t, svc, svc.RunPortingCard(bF2.ID, cF2.ID).Data); st.Status != taskqueue.StatusSucceeded {
		t.Fatalf("F2 boot hash footer sign failed: %+v", st.PublicError)
	}
	signedBoot := svc.GetPortingBoard(bF2.ID).Data.Cards[0].LastRun.OutputPaths[0]
	vbInsp, err := avb.InspectImage(ctx, signedBoot)
	if err != nil || vbInsp.Metadata == nil || vbInsp.Metadata.SignatureStatus != "valid" {
		t.Fatalf("F2 signed boot footer failed avb.InspectImage: %+v err=%v", vbInsp, err)
	}
	if st, _ := os.Stat(signedBoot); st.Size() != 65536 {
		t.Fatalf("F2 signed boot size=%d want 65536", st.Size())
	}

	// N4: build a vbmeta with a ChainPartitionDescriptor -> CardOutputAVB MUST list it as unsynced (never silent)!
	chainDesc := buildChainDescriptorBytes("vbmeta_system", 1, avb.EncodePublicKey(&privKey.PublicKey))
	auxLen := (len(chainDesc) + 63) &^ 63
	rawVB := make([]byte, 256+auxLen)
	copy(rawVB[0:4], "AVB0")
	binary.BigEndian.PutUint32(rawVB[4:8], 1)
	binary.BigEndian.PutUint64(rawVB[20:28], uint64(auxLen))
	binary.BigEndian.PutUint64(rawVB[104:112], uint64(len(chainDesc)))
	copy(rawVB[256:], chainDesc)
	vbUnsigned := filepath.Join(tmp, "vb_chain.unsigned")
	vbSigned := filepath.Join(tmp, "vb_chain.img")
	_ = os.WriteFile(vbUnsigned, rawVB, 0o644)
	if _, err := avb.SignStandalone(ctx, vbUnsigned, keyPath, keyInfo.SHA256, vbSigned, nil); err != nil {
		t.Fatalf("SignStandalone chain vbmeta: %v", err)
	}
	bN4 := svc.CreatePortingBoard("n4-test", string(porting.PortBlank)).Data
	cN4 := porting.NewCard(porting.CardOutputAVB, porting.ColOutput)
	cN4.Config["sourcePath"] = vbSigned
	cN4.Config["keyPath"] = keyPath
	cN4.Config["keySha256"] = keyInfo.SHA256
	cN4.Config["flags"] = "keep"
	cN4.Config["updatePartitionHashes"] = true
	bN4.Cards = []porting.Card{cN4}
	svc.SavePortingBoard(bN4)
	if st := waitAppTask(t, svc, svc.RunPortingCard(bN4.ID, cN4.ID).Data); st.Status != taskqueue.StatusSucceeded {
		t.Fatalf("N4 AVB run failed: %+v", st.PublicError)
	}
	n4Run := svc.GetPortingBoard(bN4.ID).Data.Cards[0].LastRun
	if !strings.Contains(n4Run.Summary, "vbmeta_system(chain:未同步") || len(n4Run.MissedRules) == 0 {
		t.Fatalf("N4 must explicitly list unsynced chain descriptor, got summary=%q missed=%+v", n4Run.Summary, n4Run.MissedRules)
	}

	// 5. Test N6: vendor_boot ramdisk growth beyond original partition size triggers explicit overflow warning!
	rdSmall, _ := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{{Name: "init", Mode: 0o100755, Data: []byte("hi")}}, "gzip")
	origVB, err := (&bootimg.ParsedVendorBoot{
		Info:          bootimg.VendorBootInfo{HeaderVersion: 3, PageSize: 4096, Cmdline: "androidboot.test=1"},
		VendorRamdisk: rdSmall,
	}).Build(0)
	if err != nil {
		t.Fatal(err)
	}
	vbPath := filepath.Join(tmp, "vendor_boot.img")
	_ = os.WriteFile(vbPath, origVB, 0o644)
	vbWork := filepath.Join(tmp, "vb_work")
	if _, err := bootimg.UnpackVendorBootToDir(vbPath, vbWork); err != nil {
		t.Fatal(err)
	}
	// Add 64 KiB of incompressible random bytes into vendor_ramdisk to exceed original vendor_boot size!
	bigBlob := make([]byte, 64*1024)
	_, _ = rand.Read(bigBlob)
	_ = os.WriteFile(filepath.Join(vbWork, bootimg.VendorRamdiskDirName, "big.bin"), bigBlob, 0o644)
	vbRepack, err := bootimg.RepackVendorBootFromDir(vbWork, filepath.Join(tmp, "vb_out"), bootimg.VendorBootRepackOptions{OutputName: "vendor_boot_big.img"})
	if err != nil {
		t.Fatalf("RepackVendorBootFromDir: %v", err)
	}
	if vbRepack.OverflowBytes <= 0 || len(vbRepack.Warnings) == 0 || !strings.Contains(vbRepack.Warnings[0], "超出") {
		t.Fatalf("N6 expected overflow warning and OverflowBytes>0, got overflow=%d warnings=%+v", vbRepack.OverflowBytes, vbRepack.Warnings)
	}

	// 6. Test N5: partial_update alone is NOT incremental; SOURCE_COPY merges cleanly with BaseImagesDir!
	_ = devicelog.SELinuxSecilcResult{} // compile check
	partData := bytes.Repeat([]byte("BASE_DELTA_BLK_!"), 256) // 4096 bytes
	partHash := sha256.Sum256(partData)
	partialOnly := filepath.Join(tmp, "partial_full.bin")
	writeSimplePayload(t, &payload.DeltaArchiveManifest{
		BlockSize:     4096,
		MinorVersion:  0,
		PartialUpdate: true,
		Partitions: []payload.PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &payload.PartitionInfoMeta{Size: 4096, Hash: partHash[:]},
			Operations: []payload.InstallOperation{{
				Type:           payload.OpReplace,
				DataOffset:     0,
				DataLength:     4096,
				DstExtents:     []payload.Extent{{StartBlock: 0, NumBlocks: 1}},
				DataSHA256Hash: partHash[:],
			}},
		}},
	}, partData, partialOnly)
	pInsp, err := payload.Inspect(ctx, partialOnly)
	if err != nil {
		t.Fatal(err)
	}
	if pInsp.IsIncremental || !pInsp.PartialUpdate {
		t.Fatalf("N5 partial_update=true without delta ops must NOT false-positive as incremental: %+v", pInsp)
	}

	// SOURCE_COPY delta merge with BaseImagesDir -> SHA-256 verified!
	baseImgDir := filepath.Join(tmp, "delta_base_imgs")
	_ = os.MkdirAll(baseImgDir, 0o755)
	_ = os.WriteFile(filepath.Join(baseImgDir, "system.img"), partData, 0o644)
	deltaSrcCopy := filepath.Join(tmp, "delta_srccopy.bin")
	writeSimplePayload(t, &payload.DeltaArchiveManifest{
		BlockSize:    4096,
		MinorVersion: 7,
		Partitions: []payload.PartitionUpdate{{
			PartitionName:    "system",
			OldPartitionInfo: &payload.PartitionInfoMeta{Size: 4096, Hash: partHash[:]},
			NewPartitionInfo: &payload.PartitionInfoMeta{Size: 4096, Hash: partHash[:]},
			Operations: []payload.InstallOperation{{
				Type:       payload.OpSourceCopy,
				SrcExtents: []payload.Extent{{StartBlock: 0, NumBlocks: 1}},
				DstExtents: []payload.Extent{{StartBlock: 0, NumBlocks: 1}},
			}},
		}},
	}, nil, deltaSrcCopy)
	mergeRep, err := payload.ExtractPartitions(ctx, deltaSrcCopy, nil, filepath.Join(tmp, "delta_merged_out"), payload.ExtractOptions{
		AllowIncremental: true,
		BaseImagesDir:    baseImgDir,
	}, nil)
	if err != nil {
		t.Fatalf("N5 SOURCE_COPY delta merge failed: %v", err)
	}
	if len(mergeRep.Partitions) != 1 || !mergeRep.Partitions[0].Verified || mergeRep.Partitions[0].DeltaOpsSkipped != 0 {
		t.Fatalf("N5 expected SOURCE_COPY merged partition to verify SHA-256: %+v", mergeRep.Partitions)
	}

	// 7. Test N3 write-failure rollback:
	// (a) When snapshot board dir is blocked, ApplySELinuxPolicyPatch MUST fail cleanly without mutating plat_sepolicy.cil.
	seOrig := "(allow init rootfs (dir (read)))\n"
	seWork := filepath.Join(tmp, "se_n3_work")
	seFile := filepath.Join(seWork, "etc", "selinux", "plat_sepolicy.cil")
	_ = os.MkdirAll(filepath.Dir(seFile), 0o755)
	_ = os.WriteFile(seFile, []byte(seOrig), 0o644)
	blockedBoardID := "blocked-snap-board"
	snapRootDir := filepath.Join(tmp, "OmniForge_Data", internalDataDir, "porting-snapshots")
	_ = os.MkdirAll(snapRootDir, 0o755)
	_ = os.WriteFile(filepath.Join(snapRootDir, blockedBoardID), []byte("file-blocks-dir"), 0o644)
	avcExt := devicelog.ParseAVCDeniedText(`[ 1.0] avc: denied { read } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file`)
	seFail := svc.ApplySELinuxPolicyPatch(SELinuxPatchRequest{
		BoardID:       blockedBoardID,
		WorkTreeRoot:  seWork,
		TargetRelPath: "etc/selinux/plat_sepolicy.cil",
		Rules:         avcExt.Rules,
		SelectedIDs:   []string{avcExt.Rules[0].ID},
	})
	if seFail.OK {
		t.Fatalf("expected ApplySELinuxPolicyPatch to fail when snapshot dir is blocked")
	}
	if gotSE, _ := os.ReadFile(seFile); string(gotSE) != seOrig {
		t.Fatalf("N3 failed: plat_sepolicy.cil was mutated despite snapshot failure: %q", string(gotSE))
	}
	// (b) Verify RevertPending with []string{seWork} (cleanRoot) truly restores a mutated plat_sepolicy.cil byte-for-byte
	// (whereas the old buggy []string{seFile} failed validateTargetWithinRoots).
	pendingSnap := svc.portingSnaps.Begin("se-revert-test", "c-se", "se-revert")
	if err := svc.portingSnaps.RecordBeforeWrite(pendingSnap, seFile); err != nil {
		t.Fatalf("RecordBeforeWrite: %v", err)
	}
	if err := os.WriteFile(seFile, []byte(seOrig+"(allow mut mut (file (read)))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.portingSnaps.RevertPending(pendingSnap, []string{seWork}); err != nil {
		t.Fatalf("N3 RevertPending with cleanRoot failed: %v", err)
	}
	if gotSE, _ := os.ReadFile(seFile); string(gotSE) != seOrig {
		t.Fatalf("N3 RevertPending did not restore original bytes: got=%q want=%q", string(gotSE), seOrig)
	}
}

func buildChainDescriptorBytes(partition string, rollbackLoc uint32, pubKey []byte) []byte {
	bodyLen := 76 + len(partition) + len(pubKey)
	padded := (bodyLen + 7) &^ 7
	desc := make([]byte, 16+padded)
	binary.BigEndian.PutUint64(desc[0:], 4) // AVB_DESCRIPTOR_TAG_CHAIN_PARTITION
	binary.BigEndian.PutUint64(desc[8:], uint64(padded))
	binary.BigEndian.PutUint32(desc[16:], rollbackLoc)
	binary.BigEndian.PutUint32(desc[20:], uint32(len(partition)))
	binary.BigEndian.PutUint32(desc[24:], uint32(len(pubKey)))
	pos := 16 + 76
	pos += copy(desc[pos:], partition)
	copy(desc[pos:], pubKey)
	return desc
}

func writeSimplePayload(t *testing.T, m *payload.DeltaArchiveManifest, data []byte, outPath string) {
	t.Helper()
	// Build via payload.BuildStructuralPayload when possible; for custom delta manifests, encode CrAU v2 header directly.
	var mb []byte
	mb = appendVarintPB(mb, 3, uint64(m.BlockSize))
	if m.MinorVersion > 0 {
		mb = appendVarintPB(mb, 12, uint64(m.MinorVersion))
	}
	if m.PartialUpdate {
		mb = appendVarintPB(mb, 16, 1)
	}
	for _, pu := range m.Partitions {
		var pb []byte
		pb = appendBytesPB(pb, 1, []byte(pu.PartitionName))
		if pu.OldPartitionInfo != nil {
			var pi []byte
			pi = appendVarintPB(pi, 1, pu.OldPartitionInfo.Size)
			if len(pu.OldPartitionInfo.Hash) > 0 {
				pi = appendBytesPB(pi, 2, pu.OldPartitionInfo.Hash)
			}
			pb = appendBytesPB(pb, 6, pi)
		}
		if pu.NewPartitionInfo != nil {
			var pi []byte
			pi = appendVarintPB(pi, 1, pu.NewPartitionInfo.Size)
			if len(pu.NewPartitionInfo.Hash) > 0 {
				pi = appendBytesPB(pi, 2, pu.NewPartitionInfo.Hash)
			}
			pb = appendBytesPB(pb, 7, pi)
		}
		for _, op := range pu.Operations {
			var ob []byte
			ob = appendVarintPB(ob, 1, uint64(op.Type))
			if op.DataLength > 0 || op.DataOffset > 0 {
				ob = appendVarintPB(ob, 2, op.DataOffset)
				ob = appendVarintPB(ob, 3, op.DataLength)
			}
			for _, ext := range op.SrcExtents {
				var eb []byte
				eb = appendVarintPB(eb, 1, ext.StartBlock)
				eb = appendVarintPB(eb, 2, ext.NumBlocks)
				ob = appendBytesPB(ob, 4, eb)
			}
			for _, ext := range op.DstExtents {
				var eb []byte
				eb = appendVarintPB(eb, 1, ext.StartBlock)
				eb = appendVarintPB(eb, 2, ext.NumBlocks)
				ob = appendBytesPB(ob, 6, eb)
			}
			if len(op.DataSHA256Hash) > 0 {
				ob = appendBytesPB(ob, 8, op.DataSHA256Hash)
			}
			pb = appendBytesPB(pb, 8, ob)
		}
		mb = appendBytesPB(mb, 13, pb)
	}
	var hdr bytes.Buffer
	hdr.WriteString("CrAU")
	_ = binary.Write(&hdr, binary.BigEndian, uint64(2))
	_ = binary.Write(&hdr, binary.BigEndian, uint64(len(mb)))
	_ = binary.Write(&hdr, binary.BigEndian, uint32(0))
	hdr.Write(mb)
	hdr.Write(data)
	if err := os.WriteFile(outPath, hdr.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendVarintPB(dst []byte, fieldNum, val uint64) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|0)
	return binary.AppendUvarint(dst, val)
}

func appendBytesPB(dst []byte, fieldNum uint64, val []byte) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(val)))
	return append(dst, val...)
}
