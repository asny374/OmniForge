package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/erofs/go-erofs"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootFilesystemPrecheckGatesStandaloneReplacements(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "成品 工程")
	svc, err := NewService(program)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	original := filepath.Join(root, "原始 vendor.img")
	proposed := filepath.Join(root, "替换 vendor.img")
	source := filepath.Join(root, "原厂 模拟线刷包.tgz")
	writeFilesystemTestEROFS(t, original, "old", false, false)
	sourceImage, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	const member = "rom/images/vendor.img"
	writeP1Archive(t, source, map[string][]byte{member: sourceImage, "rom/images/boot.img": []byte("boot")})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatalf("preview failed: %+v", preview.PublicError)
	}
	replacements := []fastboot.Replacement{{Member: member, Source: proposed}}
	check := func() fastbootFilesystemExport {
		t.Helper()
		task := waitImageTestTask(t, svc, svc.PrecheckFastbootFilesystems(preview.ID, replacements, output))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("P2/P3 task failed: %+v", task.PublicError)
		}
		result := task.ResultData.(fastbootFilesystemExport)
		data, err := os.ReadFile(result.ReportPath)
		if err != nil || !json.Valid(data) || pathIdentity(filepath.Dir(result.ReportDir)) != pathIdentity(filepath.Join(program, "fastboot-reports")) ||
			result.SourceSHA256 != preview.ResultData.(fastboot.Preview).SHA256 || len(result.Checks) != 1 {
			t.Fatalf("incorrect filesystem report: %+v, %v", result, err)
		}
		return result
	}
	repack := func() taskqueue.TaskSnapshot {
		t.Helper()
		return waitImageTestTask(t, svc, svc.RepackFastboot(preview.ID, replacements, output, true))
	}

	writeFilesystemTestEROFS(t, proposed, "edited", false, false)
	baseline := check()
	if baseline.Blocked || baseline.Checks[0].Status != "warning" ||
		!slices.ContainsFunc(baseline.Checks[0].Findings, func(f precheck.Finding) bool {
			return f.DisplayPath == "/build.prop" && f.Category == precheck.CategoryBaselineExisting
		}) {
		t.Fatalf("pre-existing missing labels should be warnings: %+v", baseline)
	}
	success := repack()
	export, ok := success.ResultData.(fastbootRepackExport)
	if !ok || success.Status != taskqueue.StatusSucceeded || export.FilesystemChecks.Blocked ||
		export.FilesystemChecks.Checks[0].Status != "warning" {
		t.Fatalf("baseline warning blocked export: %+v", success)
	}

	// A fresh read of the same path must catch a replacement changed since precheck.
	writeFilesystemTestEROFS(t, proposed, "edited", true, false)
	task := repack()
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil ||
		task.PublicError.Code != apperr.CodePrecheckBlocked || task.PublicError.RuleID != precheck.RuleP2 {
		t.Fatalf("export missed new unlabeled path: %+v", task)
	}
	changed := check()
	if !changed.Blocked || !slices.ContainsFunc(changed.Checks[0].Findings, func(f precheck.Finding) bool {
		return f.DisplayPath == "/new.prop" && f.Category == precheck.CategoryNewIssue && f.Severity == precheck.SeverityBlocking
	}) {
		t.Fatalf("new unlabeled path missing in precheck report: %+v", changed)
	}
	if files, err := os.ReadDir(output); err != nil || len(files) != 1 || files[0].Name() != filepath.Base(export.OutputDir) {
		t.Fatalf("blocked export left an archive or scratch files: %v, %v", files, err)
	}

	settings := svc.settingsMgr.Get()
	settings.PrecheckRules[precheck.RuleP2] = false
	if _, err := svc.settingsMgr.Update(settings); err != nil {
		t.Fatal(err)
	}
	if filtered := check(); filtered.Blocked || filtered.Checks[0].Status != "passed" || filtered.Rules.P2 || !filtered.Rules.P3 {
		t.Fatalf("P2/P3 switches were ignored: %+v", filtered)
	}
	writeFilesystemTestEROFS(t, proposed, "edited", false, true)
	task = repack()
	if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.RuleID != precheck.RuleP3 {
		t.Fatalf("invalid capability xattr bypassed P3: %+v", task)
	}
	writeP1Fixture(t, proposed, []byte("no filesystem"))
	if info := check(); !info.Blocked || info.Checks[0].Findings[0].Category != precheck.CategoryUncomparable {
		t.Fatalf("recognized original filesystem silently replaced by unknown data: %+v", info)
	}
}

func writeFilesystemTestEROFS(t *testing.T, filename, contents string, addNode, invalidCapability bool) {
	t.Helper()
	output, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	w := erofs.Create(output, erofs.WithTempDir(filepath.Dir(filename)))
	names := []string{"/build.prop"}
	if addNode {
		names = append(names, "/new.prop")
	}
	for _, name := range names {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if invalidCapability {
		if err := w.Setxattr("/build.prop", "security.capability", "broken"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}
