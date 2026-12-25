//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/oppo"
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func buildTestSparseShard(t *testing.T, outPath string, blockSize, totalBlocks, rawAtBlock uint32, payload []byte) {
	t.Helper()
	rawBlocks := uint32(len(payload)) / blockSize
	type chDef struct {
		typ    uint16
		blocks uint32
		data   []byte
	}
	var chunks []chDef
	if rawAtBlock > 0 {
		chunks = append(chunks, chDef{sparse.ChunkTypeDontCare, rawAtBlock, nil})
	}
	chunks = append(chunks, chDef{sparse.ChunkTypeRaw, rawBlocks, payload})
	if tail := totalBlocks - rawAtBlock - rawBlocks; tail > 0 {
		chunks = append(chunks, chDef{sparse.ChunkTypeDontCare, tail, nil})
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sparse.Magic))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(28))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(12))
	_ = binary.Write(&buf, binary.LittleEndian, blockSize)
	_ = binary.Write(&buf, binary.LittleEndian, totalBlocks)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(chunks)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	for _, ch := range chunks {
		_ = binary.Write(&buf, binary.LittleEndian, ch.typ)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
		_ = binary.Write(&buf, binary.LittleEndian, ch.blocks)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(12+len(ch.data)))
		if len(ch.data) > 0 {
			_, _ = buf.Write(ch.data)
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBatch70OppoOfpPluginClosedLoopAndSuperMerge(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "欧珀 成品 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Compile the REAL cmd/plugins/oppo-ofp standalone plugin executable into <dataRoot>/plugins/.
	pluginBin := filepath.Join(dataRoot, "plugins", "oppo-ofp.exe")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command(goBin, "build", "-mod=vendor", "-o", pluginBin, "./cmd/plugins/oppo-ofp")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to compile real oppo-ofp plugin: %v\n%s", err, string(out))
	}

	// 2. Service.ListPlugins discovers oppo-ofp.exe as StatusReady with all 4 supported tasks.
	listed := svc.ListPlugins()
	if !listed.OK {
		t.Fatalf("ListPlugins failed: %+v", listed.Error)
	}
	var pluginID string
	for _, p := range listed.Data.Plugins {
		if p.Status == pluginhost.StatusReady && strings.Contains(p.FileName, "oppo-ofp") {
			pluginID = p.ID
			break
		}
	}
	if pluginID == "" {
		t.Fatalf("oppo-ofp plugin not discovered as ready: %+v", listed.Data.Plugins)
	}

	// 3. Construct a realistic Qualcomm OFP containing boot.img + 2 ordered sparse super shards + super_map.csv.txt.
	fixtureDir := filepath.Join(root, "OFP 原始 样本")
	bootOrig := bytes.Repeat([]byte("OPPO_FIND_X7_BOOT_IMAGE_"), 12000) // ~288 KiB > 256 KiB
	bootFile := filepath.Join(fixtureDir, "boot.img")
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bootFile, bootOrig, 0o644); err != nil {
		t.Fatal(err)
	}
	s0Bytes := bytes.Repeat([]byte("S0"), 2048) // 4096 B
	s1Bytes := bytes.Repeat([]byte("S1"), 2048) // 4096 B
	s0Path := filepath.Join(fixtureDir, "super.0.1111.img")
	s1Path := filepath.Join(fixtureDir, "super.1.2222.img")
	buildTestSparseShard(t, s0Path, 4096, 2, 0, s0Bytes)
	buildTestSparseShard(t, s1Path, 4096, 2, 1, s1Bytes)

	mapPath := filepath.Join(fixtureDir, "super_map.csv.txt")
	if err := os.WriteFile(mapPath, []byte("nv_id,region,s0,s1\n10010111,CN_OPEN,super.0.1111.img,super.1.2222.img\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ofpInput := filepath.Join(root, "原包 目录", "PHZ110_14.0.0.500.ofp")
	customKey := []byte{0xd6, 0xdc, 0xcf, 0x0a, 0xdf, 0x53, 0x62, 0x1a, 0x51, 0x2a, 0x29, 0xd7, 0x6d, 0x23, 0x1a, 0x21}
	customIV := []byte{0x56, 0x2e, 0x17, 0x99, 0x6d, 0x09, 0x3d, 0x28, 0xdd, 0xb3, 0xba, 0x69, 0x5a, 0x2e, 0x6f, 0x58}
	_, err = oppo.WriteOFPQC(
		context.Background(),
		"PHZ110",
		0x1000,
		oppo.QCKeyProfile{Name: "qc-v1-a", Key: customKey, IV: customIV},
		[]oppo.EntryInfo{
			{Label: "boot", RelativePath: "boot.img", EncryptLength: oppo.DefaultEncryptLength},
			{Label: "super0", RelativePath: "super.0.1111.img", EncryptLength: 0x1000},
			{Label: "super1", RelativePath: "super.1.2222.img", EncryptLength: 0x1000},
			{Label: "super_map", RelativePath: "super_map.csv.txt", EncryptLength: 0},
		},
		[]string{bootFile, s0Path, s1Path, mapPath},
		ofpInput,
		nil,
	)
	if err != nil {
		t.Fatalf("failed to build OFP fixture: %v", err)
	}

	// 4. Plugin task: inspect
	inspTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "inspect",
		InputPath:  ofpInput,
		OutputRoot: outputRoot,
	}))
	if inspTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("oppo inspect failed: %+v", inspTask.PublicError)
	}
	inspExp := inspTask.ResultData.(PluginRunExport)
	if inspExp.Result.Metadata["format"] != oppo.FormatOFPQC || inspExp.Result.Metadata["hasSuperMap"] != true {
		t.Fatalf("unexpected inspect metadata: %+v", inspExp.Result.Metadata)
	}

	// 5. Plugin task: unpack (full OFP decryption)
	unpackTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "unpack",
		InputPath:  ofpInput,
		OutputRoot: outputRoot,
	}))
	if unpackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("oppo unpack failed: %+v", unpackTask.PublicError)
	}
	unpackExp := unpackTask.ResultData.(PluginRunExport)
	extractedBoot := filepath.Join(unpackExp.OutputDir, "images", "boot.img")
	gotBoot, err := os.ReadFile(extractedBoot)
	if err != nil || !bytes.Equal(gotBoot, bootOrig) {
		t.Fatalf("extracted boot.img mismatch: err=%v", err)
	}

	// 6. Plugin task: merge_super (Spec Section 11 item 10: ordered same-carrier merge via super_map.csv.txt)
	mergeTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "merge_super",
		InputPath:  unpackExp.OutputDir,
		OutputRoot: outputRoot,
		ParamsJSON: `{"nv_id": "10010111"}`,
	}))
	if mergeTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("oppo merge_super failed: %+v", mergeTask.PublicError)
	}
	mergeExp := mergeTask.ResultData.(PluginRunExport)
	mergedPath, _ := mergeExp.Result.Metadata["outputPath"].(string)
	mergedRaw, err := os.ReadFile(mergedPath)
	if err != nil {
		t.Fatalf("failed reading merged super.raw.img: %v", err)
	}
	if !bytes.Equal(mergedRaw, append(append([]byte{}, s0Bytes...), s1Bytes...)) {
		t.Fatalf("merged super.raw.img content mismatch")
	}

	// 7. Edit boot.img inside unpacked dir, then run plugin task: repack (Phase 2 OFP closed loop!)
	editedBoot := append([]byte("OMNIFORGE_OFP_EDITED_"), bootOrig[21:]...)
	if err := os.WriteFile(extractedBoot, editedBoot, 0o644); err != nil {
		t.Fatal(err)
	}
	repackTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "repack",
		InputPath:  unpackExp.OutputDir,
		OutputRoot: outputRoot,
		ParamsJSON: `{"output_name": "PHZ110_custom.ofp"}`,
	}))
	if repackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("oppo repack failed: %+v", repackTask.PublicError)
	}
	repackExp := repackTask.ResultData.(PluginRunExport)
	repackedOFP, _ := repackExp.Result.Metadata["outputPath"].(string)
	if repackedOFP == "" {
		t.Fatalf("missing outputPath in repack metadata: %+v", repackExp.Result.Metadata)
	}

	// 8. Re-unpack repacked OFP through the plugin and verify editedBoot matches byte-for-byte!
	verifyUnpack := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "unpack",
		InputPath:  repackedOFP,
		OutputRoot: outputRoot,
	}))
	if verifyUnpack.Status != taskqueue.StatusSucceeded {
		t.Fatalf("re-unpack repacked OFP failed: %+v", verifyUnpack.PublicError)
	}
	verifyExp := verifyUnpack.ResultData.(PluginRunExport)
	gotEdited, err := os.ReadFile(filepath.Join(verifyExp.OutputDir, "images", "boot.img"))
	if err != nil || !bytes.Equal(gotEdited, editedBoot) {
		t.Fatalf("repacked OFP boot.img mismatch after re-unpack")
	}

	// 9. Verify WorkspaceStorage tracks plugin outputs and FactoryReset cleans outputs & reports while keeping pluginBin.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount == 0 {
		t.Fatalf("expected plugin outputs tracked in workspace storage: %+v", storage)
	}
	resetRes := svc.FactoryReset(factoryResetConfirmation)
	if !resetRes.OK {
		t.Fatalf("FactoryReset failed: %+v", resetRes.Error)
	}
	if _, err := os.Stat(pluginBin); err != nil {
		t.Fatalf("installed oppo-ofp.exe must remain after FactoryReset: %v", err)
	}
	if _, err := os.Stat(unpackExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected plugin output dir removed after FactoryReset")
	}
}
