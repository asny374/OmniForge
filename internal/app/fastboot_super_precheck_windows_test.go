package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootSuperP4GatesWholeImageReplacement(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "成品")
	svc, err := NewService(program)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	defer svc.Shutdown(ctx)
	tools, err := svc.tools.EnsurePartitionTools(svc.settingsMgr.Get().Paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	build := func(t *testing.T, name, alignment, slots string) string {
		t.Helper()
		writeP1Fixture(t, filepath.Join(root, "system.img"), bytes.Repeat([]byte{0x71}, 8192))
		args := []string{"--metadata-size", "65536", "--metadata-slots", slots,
			"--device", "super:16777216:" + alignment + ":0", "--group", "main_a:7340032",
			"--partition", "system_a:readonly:8192:main_a", "--image", "system_a=system.img",
			"--output", name, "--virtual-ab"}
		if _, err := svc.runner.Run(ctx, executil.Request{BinaryPath: tools.MakeExe, WorkDir: root, Args: args}); err != nil {
			t.Fatal(apperr.AsError(err).LogSummary())
		}
		return filepath.Join(root, name)
	}
	read := func(t *testing.T, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	const member = "rom/images/super.img"
	preview := func(t *testing.T, base string, data []byte) string {
		t.Helper()
		source := filepath.Join(root, base+".tgz")
		writeP1Archive(t, source, map[string][]byte{member: data})
		task := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("preview failed: %+v", task.PublicError)
		}
		return task.ID
	}
	check := func(t *testing.T, previewID, replacement string) fastbootFilesystemExport {
		t.Helper()
		task := waitImageTestTask(t, svc, svc.PrecheckFastbootFilesystems(previewID, []fastboot.Replacement{{Member: member, Source: replacement}}, output))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("standalone P4 check failed: %+v", task.PublicError)
		}
		report := task.ResultData.(fastbootFilesystemExport)
		if len(report.SuperChecks) != 1 || report.SuperChecks[0].Member != member || pathIdentity(filepath.Dir(report.ReportDir)) != pathIdentity(filepath.Join(program, "fastboot-reports")) ||
			bytes.Contains(read(t, report.ReportPath), []byte(".fastboot-original-")) {
			t.Fatalf("missing P4 report: %+v", report)
		}
		return report
	}
	repack := func(t *testing.T, previewID, replacement string) taskqueue.TaskSnapshot {
		t.Helper()
		return waitImageTestTask(t, svc, svc.RepackFastboot(previewID, []fastboot.Replacement{{Member: member, Source: replacement}}, output, true))
	}
	assertBlocked := func(t *testing.T, task taskqueue.TaskSnapshot) {
		t.Helper()
		if task.Status != taskqueue.StatusFailed || task.PublicError == nil ||
			task.PublicError.Code != apperr.CodePrecheckBlocked || task.PublicError.RuleID != precheck.RuleP4 {
			t.Fatalf("expected tagged P4 export block: %+v", task)
		}
	}

	raw := build(t, "source.img", "1048576", "2")
	misaligned := build(t, "misaligned.img", "4096", "2")
	healthy := read(t, raw)
	id := preview(t, "标准对齐", healthy)
	alignment := check(t, id, misaligned)
	if !alignment.Blocked || len(alignment.SuperChecks[0].Slots) != 2 ||
		!slices.ContainsFunc(alignment.SuperChecks[0].Slots[0].Findings, func(f precheck.SuperFinding) bool {
			return f.Code == precheck.CodeSuperAlignmentNot1MiB && f.Category == precheck.CategoryNewIssue
		}) {
		t.Fatalf("new alignment failure not recorded: %+v", alignment)
	}
	assertBlocked(t, repack(t, id, misaligned))

	// The first slot remains valid while the second uses its backup, then loses both copies.
	damaged := bytes.Clone(healthy)
	const secondary = 3*4096 + 65536
	const secondaryBackup = secondary + 2*65536
	damaged[secondary] ^= 1
	path := filepath.Join(root, "备用槽位.img")
	writeP1Fixture(t, path, damaged)
	if report := check(t, id, path); report.Blocked || report.SuperChecks[0].Slots[1].Status != "passed" {
		t.Fatalf("readable backup slot rejected: %+v", report)
	}
	damaged[secondaryBackup] ^= 1
	writeP1Fixture(t, path, damaged)
	if report := check(t, id, path); !report.Blocked || report.SuperChecks[0].Slots[0].Status != "passed" ||
		report.SuperChecks[0].Slots[1].Status != "blocked" {
		t.Fatalf("unchecked second slot accepted for export: %+v", report)
	}
	assertBlocked(t, repack(t, id, path))
	three := build(t, "three.img", "1048576", "3")
	if report := check(t, id, three); !report.Blocked || !slices.ContainsFunc(report.SuperChecks[0].Findings, func(f precheck.SuperFinding) bool {
		return f.Code == precheck.CodeSuperSlotCountChanged
	}) {
		t.Fatalf("slot count regression missing: %+v", report)
	}
	if outputs, err := os.ReadDir(output); err != nil || len(outputs) != 0 {
		t.Fatalf("blocked runs left output or temporary files: %v, %v", outputs, err)
	}

	encoded := filepath.Join(root, "稀疏 super.img")
	if err := sparse.SparseFromFile(ctx, misaligned, encoded, 4096, nil); err != nil {
		t.Fatal(err)
	}
	oldWarning := preview(t, "原包已有 4 KiB 对齐", read(t, encoded))
	success := repack(t, oldWarning, encoded)
	export, ok := success.ResultData.(fastbootRepackExport)
	if !ok || success.Status != taskqueue.StatusSucceeded || export.FilesystemChecks.Blocked ||
		export.FilesystemChecks.SuperChecks[0].Status != "warning" || export.VerifiedMembers == 0 {
		t.Fatalf("existing P4 warning blocked a valid Sparse export: %+v", success)
	}
	settings := svc.settingsMgr.Get()
	settings.PrecheckRules[precheck.RuleP4] = false
	if _, err := svc.settingsMgr.Update(settings); err != nil {
		t.Fatal(err)
	}
	success = repack(t, id, misaligned)
	export, ok = success.ResultData.(fastbootRepackExport)
	if !ok || success.Status != taskqueue.StatusSucceeded || export.FilesystemChecks.SuperChecks[0].Status != "disabled" {
		t.Fatalf("P4 switch was ignored: %+v", success)
	}
}
