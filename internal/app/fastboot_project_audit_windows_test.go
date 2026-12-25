package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootProjectAuditPersistsAndRejectsChangedSource(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	projects := filepath.Join(root, "自选 工程")
	source := filepath.Join(root, "测试 原包.tgz")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if svc != nil {
			svc.Shutdown(context.Background())
			svc = nil
		}
	}
	t.Cleanup(stop)
	vendorData, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	systemData, _ := fixtureSystemHashtree()
	const vendor, boot, system, other = "rom/images/vendor.img", "rom/images/boot.img", "rom/images/system.img", "rom/images/cust.img"
	members := map[string][]byte{vendor: vendorData, boot: []byte("bad boot"), system: systemData, other: []byte("unreferenced"),
		"rom/images/vbmeta.img": fixtureVBMeta(t, 4, vendorData)}
	writeP1Archive(t, source, members)
	sourceBytes, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatal(preview.PublicError)
	}
	imported := waitImageTestTask(t, svc, svc.ImportFastbootProject(preview.ID, []string{vendor}, projects))
	if imported.Status != taskqueue.StatusSucceeded {
		t.Fatal(imported.PublicError)
	}
	project := imported.ResultData.(fastbootProjectStatus)
	if empty := svc.GetFastbootProjectBaseline(project.ID); !empty.OK || empty.Data != nil {
		t.Fatalf("unexpected result before first audit: %+v", empty)
	}
	first := runFastbootProjectAuditTest(t, svc, project.ID, nil)
	if first.SchemaVersion != 1 || first.ProjectID != project.ID || first.SourceBytes != int64(len(sourceBytes)) ||
		first.Content.ArchiveSHA256 != project.SourceSHA256 || len(first.Images) != 5 || len(first.NoReference) != 1 || first.NoReference[0] != other ||
		first.Trust != nil || !slices.Contains(first.Unchecked, "基于外部可信公钥的包内信任链") ||
		!slices.Contains(first.Unchecked, "设备当前回滚值与厂商 ARB") || first.Super == nil || len(first.Super) != 0 ||
		!slices.Contains(first.Unchecked, "super 容量与对齐（未发现 super 镜像或编号分片）") {
		t.Fatalf("incorrect original firmware baseline: %+v", first)
	}
	if len(first.Metadata.VBMeta) != 1 || first.Metadata.VBMeta[0].Metadata == nil || first.Metadata.VBMeta[0].Metadata.RollbackIndex != 4 {
		t.Fatalf("missing original rollback index: %+v", first.Metadata)
	}
	if !slices.ContainsFunc(first.Partitions, func(entry fastboot.PartitionInspection) bool {
		return entry.Member == vendor && entry.Filesystem == "ext4" && entry.Checks != nil &&
			hasOriginalMissingLabel(entry.Checks, "/build.prop") && entry.Checks.Rules[1].Status == precheck.RuleStatusPassed
	}) || !slices.ContainsFunc(first.Partitions, func(entry fastboot.PartitionInspection) bool {
		return entry.Member == boot && entry.Checks == nil && entry.Issue != ""
	}) {
		t.Fatalf("wrong original filesystem results: %+v", first.Partitions)
	}
	want := map[string]string{vendor: "match", boot: "mismatch", system: "match"}
	for _, entry := range first.Content.Entries {
		if want[entry.Member] != entry.Status {
			t.Fatalf("unexpected audit result: %+v", entry)
		}
		delete(want, entry.Member)
	}
	if len(want) != 0 || pathIdentity(filepath.Dir(first.ReportDir)) != pathIdentity(filepath.Join(dataRoot, "fastboot-reports")) {
		t.Fatalf("baseline missing AVB checks or saved to the wrong place: %+v", want)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key := avb.EncodePublicKey(&rsaKey.PublicKey)
	keyPath := filepath.Join(root, "选择的 测试公钥.avbpubkey")
	writeP1Fixture(t, keyPath, key)
	anchor, err := avb.ReadTrustAnchor(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	latest := runFastbootProjectAuditTest(t, svc, project.ID, &anchor)
	if latest.Trust == nil || latest.Trust.AnchorSHA256 != anchor.SHA256 || len(latest.Trust.Entries) != 1 ||
		latest.Trust.Entries[0].Status != "unchecked" || slices.Contains(latest.Unchecked, "基于外部可信公钥的包内信任链") ||
		latest.ReportPath != first.ReportPath {
		t.Fatalf("a second audit did not update the same baseline with trust results: %+v", latest)
	}
	rawReport, err := os.ReadFile(latest.ReportPath)
	if err != nil || bytes.Contains(rawReport, []byte(filepath.Base(keyPath))) || !json.Valid(rawReport) {
		t.Fatalf("invalid saved baseline: %v", err)
	}
	stop()
	svc, err = NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	loaded := svc.GetFastbootProjectBaseline(project.ID)
	if !loaded.OK || loaded.Data == nil || loaded.Data.ReportPath != latest.ReportPath || loaded.Data.Trust.AnchorSHA256 != anchor.SHA256 ||
		loaded.Data.Content.ArchiveSHA256 != latest.Content.ArchiveSHA256 || len(loaded.Data.Partitions) != len(first.Partitions) {
		t.Fatalf("saved baseline not available after restart: %+v", loaded)
	}
	if data, err := os.ReadFile(source); err != nil || !bytes.Equal(data, sourceBytes) {
		t.Fatalf("audit altered its original archive: %v", err)
	}
	members[other] = []byte("changed unreferenced bytes")
	writeP1Archive(t, source, members)
	stale := waitImageTestTask(t, svc, svc.RunFastbootProjectAudit(project.ID, nil))
	if stale.Status != taskqueue.StatusFailed || !strings.Contains(stale.PublicError.UserMessage, "指纹已变化") {
		t.Fatalf("changed source accepted for a saved baseline: %+v", stale)
	}
	if after, err := os.ReadFile(latest.ReportPath); err != nil || !bytes.Equal(after, rawReport) {
		t.Fatalf("failed audit replaced the valid baseline: %v", err)
	}
	moved := filepath.Join(root, "移走的原包.tgz")
	if err := os.Rename(source, moved); err != nil {
		t.Fatal(err)
	}
	if loaded := svc.GetFastbootProjectBaseline(project.ID); !loaded.OK || loaded.Data == nil {
		t.Fatalf("saved baseline unavailable while original archive is missing: %+v", loaded)
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatal(reset.Error)
	}
	if _, err := os.Stat(latest.ReportDir); !os.IsNotExist(err) {
		t.Fatalf("baseline report survived reset: %v", err)
	}
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("reset removed an original input: %v", err)
	}
}

func TestFastbootProjectAuditSuperLayouts(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	tools, err := svc.tools.EnsurePartitionTools(svc.settingsMgr.Get().Paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	rawPath := filepath.Join(root, "super.img")
	erofsTools, err := svc.tools.EnsureErofsTools(svc.settingsMgr.Get().Paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "system")
	if err := os.Mkdir(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	writeP1Fixture(t, filepath.Join(tree, "build.prop"), bytes.Repeat([]byte("ro.test=original\n"), 8192))
	if _, err := svc.runner.Run(ctx, executil.Request{
		BinaryPath: erofsTools.MkfsExe, RetryDLLInit: true, WorkDir: root, Args: []string{"-zlz4hc", "system.img", "system"},
	}); err != nil {
		t.Fatal(apperr.AsError(err).LogSummary())
	}
	system, err := os.Stat(filepath.Join(root, "system.img"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{
		"--metadata-size", "65536", "--metadata-slots", "2",
		"--device", "super:16777216:4096:0", "--group", "main_a:7340032",
		"--partition", fmt.Sprintf("system_a:readonly:%d:main_a", system.Size()),
		"--image", "system_a=system.img", "--output", "super.img", "--virtual-ab",
	}
	if _, err := svc.runner.Run(ctx, executil.Request{BinaryPath: tools.MakeExe, WorkDir: root, Args: args}); err != nil {
		t.Fatal(apperr.AsError(err).LogSummary())
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	raw := read(rawPath)
	sparsePath := filepath.Join(root, "稀疏 super.img")
	if err := sparse.SparseFromFile(ctx, rawPath, sparsePath, 4096, nil); err != nil {
		t.Fatal(err)
	}
	encoded := read(sparsePath)
	damagedSlot := bytes.Clone(raw[:224<<10])
	// Slot 1 has no readable copy. Slot 0's metadata remains intact.
	const slotOnePrimary = 3*4096 + 65536
	const slotOneBackup = slotOnePrimary + 2*65536
	damagedSlot[slotOnePrimary] ^= 1
	damagedSlot[slotOneBackup] ^= 1
	const member = "rom/images/super.img"
	const boot = "rom/images/boot.img"
	for _, test := range []struct {
		name, state string
		data        []byte
	}{
		{"稀疏完整", "complete", encoded},
		{"原始截断与缺槽", "partial", damagedSlot},
		{"无法识别", "unchecked", []byte("not super")},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := filepath.Join(root, test.name+".tgz")
			members := map[string][]byte{
				member: test.data, boot: []byte("old boot"),
				"rom/images/vbmeta.img": fixtureVBMetaForSparsePartition(t, 4, "super", encoded),
			}
			writeP1Archive(t, source, members)
			preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
			if preview.Status != taskqueue.StatusSucceeded {
				t.Fatal(preview.PublicError)
			}
			imported := waitImageTestTask(t, svc, svc.ImportFastbootProject(preview.ID, []string{boot}, filepath.Join(root, "自选 工程")))
			if imported.Status != taskqueue.StatusSucceeded {
				t.Fatal(imported.PublicError)
			}
			project := imported.ResultData.(fastbootProjectStatus)
			result := runFastbootProjectAuditTest(t, svc, project.ID, nil)
			loaded := svc.GetFastbootProjectBaseline(project.ID)
			if !loaded.OK || loaded.Data == nil || len(loaded.Data.Super) != 1 || loaded.Data.Content.ArchiveSHA256 != result.Content.ArchiveSHA256 {
				t.Fatalf("missing persisted super baseline: %+v", loaded)
			}
			report := loaded.Data.Super[0]
			if report.Member != member || report.Status != test.state || bytes.Contains(read(result.ReportPath), []byte(".fastboot-original-")) {
				t.Fatalf("unexpected super baseline: %+v", report)
			}
			if test.state == "unchecked" {
				if report.Issue == "" || len(report.Slots) != 0 {
					t.Fatalf("missing image-level read failure: %+v", report)
				}
				return
			}
			if len(report.Slots) != 2 {
				t.Fatalf("expected both metadata slots: %+v", report)
			}
			slot := report.Slots[0]
			if slot.Status != test.state || slot.Layout == nil || slot.Layout.SourcePath != member ||
				slot.P4 == nil || slot.P4.SourcePath != member || slot.P4.AlignmentBytes != 4096 ||
				slot.P4.ABHalfLimitBytes != 8<<20 || slot.P4.TotalLogicalBytes != uint64(system.Size()) ||
				!slices.ContainsFunc(slot.P4.Findings, func(f precheck.SuperFinding) bool {
					return f.Code == precheck.CodeSuperAlignmentNot1MiB && f.Category == precheck.CategoryBaselineExisting
				}) {
				t.Fatalf("missing observed P4 result: %+v", slot)
			}
			if test.state == "complete" {
				if !slot.Layout.Sparse || report.Slots[1].Status != "complete" || !slices.ContainsFunc(result.Content.Entries, func(entry fastboot.PartitionHashAudit) bool {
					return entry.Member == member && entry.Status == "match"
				}) {
					t.Fatalf("complete Sparse layout or staged AVB check missing: %+v, %+v", report, result.Content)
				}
				if !slices.ContainsFunc(result.Partitions, func(entry fastboot.PartitionInspection) bool {
					return entry.Member == member && entry.Slot != nil && *entry.Slot == 0 && entry.Partition == "system_a" &&
						entry.Filesystem == "erofs" && entry.Checks != nil && hasOriginalMissingLabel(entry.Checks, "/build.prop") &&
						entry.Checks.Rules[1].Status == precheck.RuleStatusPassed
				}) {
					t.Fatalf("compressed EROFS inside super not checked: %+v", result.Partitions)
				}
			} else if slot.Issue == "" || slot.Layout.Sparse || slot.Layout.MissingData() == 0 || report.Slots[1].Status != "unchecked" ||
				report.Slots[1].Issue == "" || report.Slots[1].P4 != nil {
				t.Fatalf("incomplete data or unreadable slot marked as checked: %+v", report.Slots)
			}
			if files, err := filepath.Glob(filepath.Join(project.Directory, ".fastboot-original-*")); err != nil || len(files) != 0 {
				t.Fatalf("original audit left working files: %v, %v", files, err)
			}
		})
	}

	t.Run("分片原包", func(t *testing.T) {
		testFastbootProjectSuperShards(t, svc, root, raw, encoded)
	})
}

func testFastbootProjectSuperShards(t *testing.T, svc *Service, root string, raw, encoded []byte) {
	t.Helper()
	lead := testSuperSparseShard(t, raw, 0, 256<<10)
	tail := testSuperSparseShard(t, raw, 256<<10, 512<<10)
	gap := testSuperSparseShard(t, raw, 384<<10, 512<<10)
	overlap := testSuperSparseShard(t, raw, 128<<10, 512<<10)
	for _, test := range []struct {
		name, first, second string
		data                []byte
		status, issue       string
		mapped, atRoot      bool
	}{
		{"编号后缀互补", "super.img.0", "super.img.1", tail, "complete", "", false, false},
		{"下划线分片缺数据", "super_1.img", "super_2.img", gap, "partial", "完整覆盖", false, false},
		{"跳过一个编号", "super.0.img", "super.2.img", tail, "unchecked", "编号缺失", false, false},
		{"区段有冲突", "super.img.0", "super.img.1", overlap, "unchecked", "重叠", false, false},
		{"发现映射文件", "super_1.img", "super_2.img", tail, "unchecked", "super_map", true, false},
		{"归档根目录的映射文件", "super.img.0", "super.img.1", tail, "unchecked", "super_map", true, true},
		{"空分片", "super.img.0", "super.img.1", nil, "unchecked", "容器损坏", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			rootPrefix := "rom/"
			if test.atRoot {
				rootPrefix = ""
			}
			dir := rootPrefix + "images/"
			groupMember, boot := dir+"super.img", dir+"boot.img"
			first, second := dir+test.first, dir+test.second
			archive := filepath.Join(root, test.name+".tgz")
			members := map[string][]byte{first: lead, second: test.data, boot: []byte("old boot"),
				dir + "vbmeta.img": fixtureVBMetaForSparsePartition(t, 4, "super", encoded)}
			if test.mapped {
				members[rootPrefix+"super_map.csv.txt"] = []byte("version,shards")
			}
			if test.atRoot {
				members["flash_all.bat"] = []byte("rem synthetic fixture")
			}
			writeP1Archive(t, archive, members)
			preview := waitImageTestTask(t, svc, svc.PreviewFastboot(archive))
			if preview.Status != taskqueue.StatusSucceeded {
				t.Fatal(preview.PublicError)
			}
			task := waitImageTestTask(t, svc, svc.ImportFastbootProject(preview.ID, []string{boot}, filepath.Join(root, "自选 工程")))
			if task.Status != taskqueue.StatusSucceeded {
				t.Fatal(task.PublicError)
			}
			project := task.ResultData.(fastbootProjectStatus)
			report := runFastbootProjectAuditTest(t, svc, project.ID, nil)
			loaded := svc.GetFastbootProjectBaseline(project.ID)
			if !loaded.OK || loaded.Data == nil || len(loaded.Data.Super) != 1 {
				t.Fatalf("missing persisted shard baseline: %+v", loaded)
			}
			super := loaded.Data.Super[0]
			if super.Member != groupMember || super.Status != test.status || !slices.Equal(super.Shards, []string{first, second}) ||
				len(report.Images) != 4 || report.Content.ArchiveSHA256 != project.SourceSHA256 {
				t.Fatalf("wrong source identification or shard status: %+v", super)
			}
			if !slices.ContainsFunc(report.Content.Entries, func(entry fastboot.PartitionHashAudit) bool {
				return entry.Member == boot && entry.Status == "match"
			}) || slices.ContainsFunc(report.Content.Entries, func(entry fastboot.PartitionHashAudit) bool {
				return entry.Member == groupMember
			}) {
				t.Fatalf("incorrect AVB association for combined image: %+v", report.Content)
			}
			switch test.status {
			case "complete":
				if len(super.Slots) != 2 || super.Slots[0].P4 == nil ||
					super.Slots[0].Layout.FileBytes != int64(len(lead)+len(test.data)) ||
					!slices.ContainsFunc(report.Partitions, func(entry fastboot.PartitionInspection) bool {
						return entry.Member == groupMember && entry.Partition == "system_a" &&
							entry.Checks != nil && hasOriginalMissingLabel(entry.Checks, "/build.prop")
					}) {
					t.Fatalf("merged shard layout or EROFS result missing: %+v, %+v", super, report.Partitions)
				}
			case "partial":
				if len(super.Slots) != 2 || super.Slots[0].P4 == nil ||
					!slices.ContainsFunc(report.Partitions, func(entry fastboot.PartitionInspection) bool {
						return entry.Partition == "system_a" && entry.Checks == nil && strings.Contains(entry.Issue, test.issue)
					}) {
					t.Fatalf("uncovered partition data accepted: %+v, %+v", super, report.Partitions)
				}
			case "unchecked":
				if len(super.Slots) != 0 || !strings.Contains(super.Issue, test.issue) {
					t.Fatalf("ambiguous shard group checked: %+v", super)
				}
			}
			if files, err := filepath.Glob(filepath.Join(project.Directory, ".fastboot-original-*")); err != nil || len(files) != 0 {
				t.Fatalf("shard audit left staging files: %v, %v", files, err)
			}
		})
	}
}

func testSuperSparseShard(t *testing.T, raw []byte, start, end int) []byte {
	t.Helper()
	const block = 4096
	if start < 0 || end <= start || end > len(raw) || start%block != 0 || end%block != 0 || len(raw)%block != 0 {
		t.Fatal("unaligned test shard range")
	}
	var encoded bytes.Buffer
	header := make([]byte, 28)
	binary.LittleEndian.PutUint32(header, sparse.Magic)
	binary.LittleEndian.PutUint16(header[4:], 1)
	binary.LittleEndian.PutUint16(header[8:], 28)
	binary.LittleEndian.PutUint16(header[10:], 12)
	binary.LittleEndian.PutUint32(header[12:], block)
	binary.LittleEndian.PutUint32(header[16:], uint32(len(raw)/block))
	chunks := uint32(1)
	if start > 0 {
		chunks++
	}
	if end < len(raw) {
		chunks++
	}
	binary.LittleEndian.PutUint32(header[20:], chunks)
	encoded.Write(header)
	writeChunk := func(kind uint16, size int, data []byte) {
		var head [12]byte
		binary.LittleEndian.PutUint16(head[:], kind)
		binary.LittleEndian.PutUint32(head[4:], uint32(size/block))
		binary.LittleEndian.PutUint32(head[8:], uint32(12+len(data)))
		encoded.Write(head[:])
		encoded.Write(data)
	}
	if start > 0 {
		writeChunk(sparse.ChunkTypeDontCare, start, nil)
	}
	writeChunk(sparse.ChunkTypeRaw, end-start, raw[start:end])
	if end < len(raw) {
		writeChunk(sparse.ChunkTypeDontCare, len(raw)-end, nil)
	}
	return encoded.Bytes()
}

func hasOriginalMissingLabel(report *precheck.PartitionPrecheckReport, name string) bool {
	return report.BlockingCount == 0 && slices.ContainsFunc(report.Rules[0].Findings, func(f precheck.Finding) bool {
		return f.DisplayPath == name && f.Code == precheck.CodeMissingSELinuxLabel &&
			f.Category == precheck.CategoryBaselineExisting && f.Severity == precheck.SeverityWarning
	})
}

func runFastbootProjectAuditTest(t *testing.T, svc *Service, projectID string, anchor *avb.TrustAnchor) fastbootProjectAuditExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.RunFastbootProjectAudit(projectID, anchor))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("original firmware audit failed: %+v", task.PublicError)
	}
	return task.ResultData.(fastbootProjectAuditExport)
}
