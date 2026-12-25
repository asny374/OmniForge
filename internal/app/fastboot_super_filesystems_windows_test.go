package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootSuperFilesystemsGateLogicalReplacement(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(root, "自选成品")
	svc, err := NewService(filepath.Join(root, "程序数据"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	defer svc.Shutdown(ctx)
	tools, err := svc.tools.EnsurePartitionTools(svc.settingsMgr.Get().Paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	build := func(name, contents string, newNode, brokenCap bool) string {
		t.Helper()
		system := filepath.Join(root, "system.img")
		writeFilesystemTestEROFS(t, system, contents, newNode, brokenCap)
		if err := os.Truncate(system, 65536); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(system)
		if err != nil {
			t.Fatal(err)
		}
		raw := name + ".raw"
		args := []string{"--metadata-size", "65536", "--metadata-slots", "2",
			"--device", "super:16777216:1048576:0", "--group", "main_a:7340032",
			"--partition", fmt.Sprintf("system_a:readonly:%d:main_a", info.Size()),
			"--image", "system_a=system.img", "--output", raw, "--virtual-ab"}
		if _, err := svc.runner.Run(ctx, executil.Request{BinaryPath: tools.MakeExe, WorkDir: root, Args: args}); err != nil {
			t.Fatal(apperr.AsError(err).LogSummary())
		}
		encoded := filepath.Join(root, name+".img")
		if err := sparse.SparseFromFile(ctx, filepath.Join(root, raw), encoded, 4096, nil); err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	original, err := os.ReadFile(build("original", "原始内容", false, false))
	if err != nil {
		t.Fatal(err)
	}
	const member = "rom/images/super.img"
	source := filepath.Join(root, "原包.tgz")
	writeP1Archive(t, source, map[string][]byte{member: original})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatalf("preview failed: %+v", preview.PublicError)
	}
	check := func(path string) fastbootFilesystemExport {
		t.Helper()
		replacements := []fastboot.Replacement{{Member: member, Source: path}}
		task := waitImageTestTask(t, svc, svc.PrecheckFastbootFilesystems(preview.ID, replacements, output))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("logical P2/P3 precheck failed: %+v", task.PublicError)
		}
		report := task.ResultData.(fastbootFilesystemExport)
		if len(report.Checks) != 2 || report.Checks[0].Slot == nil || *report.Checks[0].Slot != 0 ||
			report.Checks[1].Slot == nil || *report.Checks[1].Slot != 1 || report.Checks[0].Partition != "system_a" ||
			report.Checks[0].Filesystem != "erofs" || report.Checks[0].ReplacementSHA == "" {
			t.Fatalf("missing slot/partition context: %+v", report)
		}
		return report
	}
	export := func(path string) taskqueue.TaskSnapshot {
		t.Helper()
		return waitImageTestTask(t, svc, svc.RepackFastboot(preview.ID, []fastboot.Replacement{{Member: member, Source: path}}, output, true))
	}
	existing := build("retained", "编辑后的内容", false, false)
	report := check(existing)
	if report.Blocked || report.Checks[0].Status != "warning" || report.SuperChecks[0].Status != "passed" {
		t.Fatalf("existing P2 warning caused a block: %+v", report)
	}
	task := export(existing)
	repacked, ok := task.ResultData.(fastbootRepackExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || repacked.VerifiedMembers == 0 ||
		repacked.FilesystemChecks.Checks[0].Status != "warning" {
		t.Fatalf("repack missed the logical filesystem report: %+v", task)
	}

	added := build("added", "新节点", true, false)
	report = check(added)
	if !report.Blocked || !slices.ContainsFunc(report.Checks[1].Findings, func(f precheck.Finding) bool {
		return f.DisplayPath == "/new.prop" && f.Category == precheck.CategoryNewIssue && f.Severity == precheck.SeverityBlocking
	}) {
		t.Fatalf("new missing label was not associated with the second slot: %+v", report)
	}
	task = export(added)
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.Code != apperr.CodePrecheckBlocked ||
		task.PublicError.RuleID != precheck.RuleP2 || !strings.Contains(task.PublicError.UserMessage, "system_a /new.prop") {
		t.Fatalf("export missed a logical P2 issue: %+v", task)
	}

	t.Run("跨编号分片", func(t *testing.T) {
		testFastbootSuperShardReplacement(t, svc, root)
	})

	settings := svc.settingsMgr.Get()
	settings.PrecheckRules[precheck.RuleP2] = false
	settings.PrecheckRules[precheck.RuleP4] = false
	if _, err := svc.settingsMgr.Update(settings); err != nil {
		t.Fatal(err)
	}
	broken := build("broken", "新增无效能力位", false, true)
	report = check(broken)
	if !report.Blocked || report.SuperChecks[0].Status != "disabled" || !slices.ContainsFunc(report.Checks[0].Findings, func(f precheck.Finding) bool {
		return f.Code == precheck.CodeInvalidCapXattr && f.RuleID == precheck.RuleP3
	}) {
		t.Fatalf("logical P3 should run with P2 and P4 disabled: %+v", report)
	}
	task = export(broken)
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.RuleID != precheck.RuleP3 {
		t.Fatalf("export missed a logical P3 issue: %+v", task)
	}
	if dirs, err := os.ReadDir(output); err != nil || len(dirs) != 1 {
		t.Fatalf("blocked exports left working files: %v, %v", dirs, err)
	}
}

func testFastbootSuperShardReplacement(t *testing.T, svc *Service, root string) {
	t.Helper()
	output := filepath.Join(root, "分片成品")
	readRaw := func(filename string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, filename+".raw"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	raw := readRaw("original")
	retained := readRaw("retained")
	added := readRaw("added")
	const (
		first    = "rom/images/super.img.0"
		second   = "rom/images/super.img.1"
		combined = "rom/images/super.img"
		boundary = 1 << 20
		end      = 2 << 20
	)
	archive := filepath.Join(root, "分片原包.tgz")
	writeP1Archive(t, archive, map[string][]byte{
		first:  testSuperSparseShard(t, raw, 0, boundary),
		second: testSuperSparseShard(t, raw, boundary, end),
	})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(archive))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatalf("split package preview failed: %+v", preview.PublicError)
	}
	replacement := func(name, member string, data []byte, start, stop int) fastboot.Replacement {
		t.Helper()
		path := filepath.Join(root, name)
		writeP1Fixture(t, path, testSuperSparseShard(t, data, start, stop))
		return fastboot.Replacement{Member: member, Source: path}
	}
	preflight := func(selections ...fastboot.Replacement) fastbootFilesystemExport {
		t.Helper()
		task := waitImageTestTask(t, svc, svc.PrecheckFastbootFilesystems(preview.ID, selections, output))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("shard preflight failed: %+v", task.PublicError)
		}
		report := task.ResultData.(fastbootFilesystemExport)
		if len(report.SuperChecks) != 1 || report.SuperChecks[0].Member != combined ||
			!slices.Equal(report.SuperChecks[0].Shards, []string{first, second}) ||
			len(report.SuperChecks[0].ReplacedShards) != len(selections) {
			t.Fatalf("preflight misidentified the group or replaced shards: %+v", report)
		}
		return report
	}
	export := func(selections ...fastboot.Replacement) taskqueue.TaskSnapshot {
		t.Helper()
		return waitImageTestTask(t, svc, svc.RepackFastboot(preview.ID, selections, output, true))
	}

	tail := replacement("retained-tail.img", second, retained, boundary, end)
	report := preflight(tail)
	if report.Blocked || len(report.Checks) != 2 || report.Checks[0].Partition != "system_a" ||
		report.Checks[0].Status != "warning" || report.SuperChecks[0].Status != "passed" ||
		report.SuperChecks[0].ReplacedShards[0].Member != second || report.SuperChecks[0].ReplacedShards[0].SHA256 == "" {
		t.Fatalf("preflight did not read both the kept metadata and new payload: %+v", report)
	}
	task := export(tail)
	built, ok := task.ResultData.(fastbootRepackExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(built.Changes) != 1 ||
		built.Changes[0].Member != second || built.VerifiedMembers < 2 || built.FilesystemChecks.Checks[0].Status != "warning" {
		t.Fatalf("valid partial replacement did not export with its findings: %+v", task)
	}

	tailWithNewNode := replacement("added-tail.img", second, added, boundary, end)
	report = preflight(tailWithNewNode)
	if !report.Blocked || !slices.ContainsFunc(report.Checks[1].Findings, func(f precheck.Finding) bool {
		return f.DisplayPath == "/new.prop" && f.RuleID == precheck.RuleP2 && f.Category == precheck.CategoryNewIssue
	}) {
		t.Fatalf("new node in replacement shard escaped P2: %+v", report)
	}
	task = export(tailWithNewNode)
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.RuleID != precheck.RuleP2 {
		t.Fatalf("missing P2 export gate for shard set: %+v", task)
	}

	shifted := replacement("shifted-tail.img", second, retained, boundary/2, end)
	report = preflight(shifted)
	if !report.Blocked || !strings.Contains(report.SuperChecks[0].Issue, "重叠") {
		t.Fatalf("overlap with a retained shard not blocked: %+v", report)
	}
	task = export(shifted)
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.RuleID != precheck.RuleP4 {
		t.Fatalf("missing P4 export gate for invalid merged view: %+v", task)
	}
	head := replacement("shifted-head.img", first, retained, 0, boundary/2)
	if report := preflight(head, shifted); report.Blocked || report.SuperChecks[0].Status != "passed" {
		t.Fatalf("coordinated changes to both shards did not restore coverage: %+v", report)
	}
	gap := replacement("gap-tail.img", second, retained, boundary+boundary/2, end)
	report = preflight(gap)
	if !report.Blocked || !slices.ContainsFunc(report.SuperChecks[0].Slots[0].Findings, func(f precheck.SuperFinding) bool {
		return f.Code == precheck.CodeSuperPartitionDataShort && f.Category == precheck.CategoryNewIssue
	}) {
		t.Fatalf("the replacement left a hole in the logical partition: %+v", report)
	}
	if dirs, err := os.ReadDir(output); err != nil || len(dirs) != 1 {
		t.Fatalf("shard checks left scratch files or extra exports: %v, %v", dirs, err)
	}
}
