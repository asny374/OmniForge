//go:build windows

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/taskqueue"
)

func TestBatch88RootInjectOutputNameValidation(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 root"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	bootPath := filepath.Join(root, "boot.img")
	payloadPath := filepath.Join(root, "magisk.apk")
	_ = os.WriteFile(bootPath, []byte("boot"), 0o644)
	_ = os.WriteFile(payloadPath, []byte("apk"), 0o644)

	badNames := []string{
		"../evil.img",
		`..\evil.img`,
		"sub/boot.img",
		`sub\boot.img`,
		"C:boot.img",
		"foo:bar.img",
		"CON",
		"CON.img",
		"nul.img",
		"LPT1.img",
		"COM3.img",
		"..",
		".",
		"boot.",
		"   ",
		"bad\x01name.img",
		"foo..bar.img",
	}
	for _, bad := range badNames {
		resp := svc.RunRootInjection(RootInjectAppRequest{
			Provider:       "magisk",
			InputImagePath: bootPath,
			PayloadPath:    payloadPath,
			OutputRoot:     filepath.Join(root, "out"),
			OutputName:     bad,
		})
		if resp.OK || resp.Error == nil || resp.Error.Code != apperr.CodeInvalidPath {
			t.Fatalf("expected CodeInvalidPath for OutputName=%q, got %+v", bad, resp)
		}
	}
}

func TestBatch88UnpackPartitionsBatchSingleNoDeadlock(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 erofs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	done := make(chan Response[string], 1)
	go func() {
		// Single source delegates to UnpackPartitionTo; must not deadlock on recursive workspaceMu.RLock.
		done <- svc.UnpackPartitionsBatch([]string{filepath.Join(root, "nonexistent.img")}, filepath.Join(root, "out"))
	}()

	select {
	case resp := <-done:
		if !resp.OK {
			t.Fatalf("expected task submission for single item batch unpack, got %+v", resp)
		}
		_ = waitImageTestTask(t, svc, resp)
	case <-time.After(3 * time.Second):
		t.Fatal("UnpackPartitionsBatch(1 item) deadlocked on workspaceMu")
	}
}

func TestBatch88DeviceLogHardening(t *testing.T) {
	addr := startSlowMockADBLogcatServer(t)
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 devlog"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Reject modifying/clearing/writing logcat options.
	badFilters := []string{
		"-c",
		"--clear",
		"-c *:E",
		"-G 16M",
		"-G16M",
		"--buffer-size=16M",
		"-P 1234",
		"--prune=1234",
		"-f /data/local/tmp/out.log",
		"-f/tmp/out.log",
		"--file=/tmp/out.log",
		"-cb main",
		"-r 1024",
		"-n 4",
		"*:E; rm -rf /",
		"$(id)",
	}
	for _, f := range badFilters {
		res := svc.StartDeviceLogCapture("smart_socket", "", addr, "MOCK-1", f)
		if res.OK || res.Error == nil || res.Error.Code != apperr.CodeInvalidPath {
			t.Fatalf("expected filterSpec=%q rejected with CodeInvalidPath, got %+v", f, res)
		}
	}

	// 2. Accept valid read-only filters and ensure rapid stop/start within same second creates distinct files.
	r1 := svc.StartDeviceLogCapture("smart_socket", "", addr, "MOCK-SAME", "-b main,crash *:I")
	if !r1.OK || !r1.Data.Capturing {
		t.Fatalf("first capture failed: %+v", r1)
	}
	file1 := r1.Data.SourceFile
	time.Sleep(30 * time.Millisecond)
	_ = svc.StopDeviceLogCapture()

	r2 := svc.StartDeviceLogCapture("smart_socket", "", addr, "MOCK-SAME", "ActivityManager:I *:S")
	if !r2.OK || !r2.Data.Capturing {
		t.Fatalf("second capture failed: %+v", r2)
	}
	file2 := r2.Data.SourceFile
	time.Sleep(30 * time.Millisecond)
	_ = svc.StopDeviceLogCapture()

	if pathIdentity(file1) == pathIdentity(file2) {
		t.Fatalf("rapid stop/start within same second collided on same raw log path: %s", file1)
	}
	if _, err := os.Stat(file1); err != nil {
		t.Fatalf("first raw log file missing: %v", err)
	}
	if _, err := os.Stat(file2); err != nil {
		t.Fatalf("second raw log file missing: %v", err)
	}

	// 3. LoadDeviceLogFile during active capture must cleanly stop capture and set capturing=false.
	sampleLog := filepath.Join(root, "replay.log")
	_ = os.WriteFile(sampleLog, []byte("12-16 10:00:00.001 100 100 I TestTag: hello world\n"), 0o644)
	if r := svc.StartDeviceLogCapture("smart_socket", "", addr, "MOCK-LIVE", "*:V"); !r.OK {
		t.Fatalf("capture start failed: %+v", r)
	}
	replay := svc.LoadDeviceLogFile(sampleLog)
	if !replay.OK {
		t.Fatalf("LoadDeviceLogFile failed: %+v", replay.Error)
	}
	if replay.Data.Status.Capturing || replay.Data.Status.Backend != "replay" {
		t.Fatalf("expected capturing=false & backend=replay after LoadDeviceLogFile, got %+v", replay.Data.Status)
	}

	// 4. ExportDeviceLogs must fail explicitly (NOT fall back to memory buffer) when sourceFile disappears.
	if err := os.Remove(sampleLog); err != nil {
		t.Fatal(err)
	}
	expMissing := svc.ExportDeviceLogs(filepath.Join(root, "out.log"), false)
	if expMissing.OK || expMissing.Error == nil || expMissing.Error.Code != apperr.CodeFileNotFound {
		t.Fatalf("expected CodeFileNotFound when backing raw sourceFile is missing, got %+v", expMissing)
	}

	// 5. exportRawLogStreamAtomic overwrites an existing target cleanly without pre-deleting.
	dst := filepath.Join(root, "atomic-dst.log")
	_ = os.WriteFile(dst, []byte("old-content\n"), 0o644)
	n, err := exportRawLogStreamAtomic(strings.NewReader("line-a\nline-b\n"), dst)
	if err != nil || n != 2 {
		t.Fatalf("exportRawLogStreamAtomic failed: n=%d err=%v", n, err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "line-a\nline-b\n" {
		t.Fatalf("unexpected atomic export content: %q", string(got))
	}
}

func TestBatch88SuperBatchDirFactoryResetAndStorage(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 super")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	projDir := svc.settingsMgr.Get().Paths.ProjectsDir
	batchDir := filepath.Join(projDir, "super-批量提取-123456")
	if err := os.MkdirAll(batchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(batchDir, "system_a.img"), []byte("sys"), 0o644)
	_ = os.WriteFile(filepath.Join(batchDir, "vendor_a.img"), []byte("vnd"), 0o644)

	if !projectOutputName.MatchString(filepath.Base(batchDir)) {
		t.Fatalf("projectOutputName regex must match %s", filepath.Base(batchDir))
	}
	if !isLegacyProject(batchDir) {
		t.Fatalf("isLegacyProject must recognize super-批量提取- dir with multiple .img files")
	}
	kind, _ := classifyWorkspaceDir(filepath.Base(batchDir))
	if kind != "super_extract_batch" {
		t.Fatalf("expected classifyWorkspaceDir kind=super_extract_batch, got %q", kind)
	}

	storage := svc.ListWorkspaceStorage()
	found := false
	for _, it := range storage.Data.Items {
		if it.Kind == "super_extract_batch" && pathIdentity(it.Path) == pathIdentity(batchDir) {
			found = true
		}
	}
	if !found {
		t.Fatalf("ListWorkspaceStorage missed super-批量提取- dir: %+v", storage.Data.Items)
	}

	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(batchDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset failed to remove super-批量提取- dir (err=%v)", err)
	}
}

func TestBatch88Ext4LayoutRelativeFilePath(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 layout"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Create a minimal managed raw ext4 partition project with build.prop.
	rawImg := filepath.Join(root, "opcust.img")
	rawData := bytes.Repeat([]byte("A"), 4096)
	_ = os.WriteFile(rawImg, rawData, 0o644)
	sum := sha256.Sum256(rawData)

	proj, err := svc.newPartitionProject(filepath.Join(root, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.WorkTree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.ContextDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := proj.register(); err != nil {
		t.Fatal(err)
	}
	ctxYAML := "schema_version: 1\npartition_name: opcust\nfilesystem_type: ext4\nwas_sparse: false\nsource_sha256: " + hex.EncodeToString(sum[:]) + "\n"
	_ = os.WriteFile(filepath.Join(proj.ContextDir, "context.yaml"), []byte(ctxYAML), 0o644)
	_ = os.WriteFile(filepath.Join(proj.ContextDir, "fs_config"), []byte("/ 0 0 0755\nbuild.prop 0 0 0644\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj.ContextDir, "file_contexts"), []byte("/ u:object_r:system_file:s0\n/build\\.prop u:object_r:system_file:s0\n"), 0o644)
	propPath := filepath.Join(proj.WorkTree, "build.prop")
	_ = os.WriteFile(propPath, []byte("ro.test.key=val1\n"), 0o644)

	// Path traversal via relative filePath must be rejected cleanly.
	bad := svc.ExportExt4Layout(proj.WorkTree, "../outside.prop", "", rawImg)
	if bad.OK || bad.Error == nil || bad.Error.Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath for traversal relative filePath, got %+v", bad)
	}

	// Valid relative filePath ("build.prop") must resolve inside project.WorkTree and reach propedit/export.
	snap := svc.ReadProp(proj.WorkTree, "build.prop")
	if !snap.OK {
		t.Fatalf("ReadProp relative path failed: %+v", snap.Error)
	}
	res := svc.ExportExt4Layout(proj.WorkTree, "build.prop", snap.Data.SHA256, rawImg)
	if !res.OK {
		t.Fatalf("expected ExportExt4Layout to accept relative filePath 'build.prop', got %+v", res.Error)
	}
	_ = waitImageTestTask(t, svc, res)
}

func TestBatch88CheckpointConcurrentClaimAndQueuedCancelRollback(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 cp"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Create a valid structural payload.bin for resume testing.
	srcDir := filepath.Join(root, "src")
	_ = os.MkdirAll(srcDir, 0o755)
	bootImg := filepath.Join(srcDir, "boot.img")
	_ = os.WriteFile(bootImg, bytes.Repeat([]byte("BOOT"), 1024), 0o644)
	built, err := payload.BuildStructuralPayload(context.Background(), []string{bootImg}, filepath.Join(root, "pout"), 4096, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Test rollback when os.MkdirAll fails inside resume closure (OutputDir is an existing regular file).
	blockingFile := filepath.Join(root, "not-a-dir")
	_ = os.WriteFile(blockingFile, []byte("file"), 0o644)
	cpFailDir := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            "cp-mkdir-fail",
		Kind:          checkpoint.KindPayloadExtract,
		Title:         "mkdir fail test",
		InputPath:     built.OutputPath,
		OutputDir:     blockingFile,
		Status:        checkpoint.StatusInterrupted,
		Steps:         []checkpoint.StepRecord{{Key: "boot", Label: "boot.img", Status: checkpoint.StepPending}},
	}
	if err := svc.checkpoints.Save(cpFailDir); err != nil {
		t.Fatal(err)
	}
	taskFail := waitImageTestTask(t, svc, svc.ResumeTaskCheckpoint("cp-mkdir-fail"))
	if taskFail.Status != taskqueue.StatusFailed {
		t.Fatalf("expected mkdir-fail resume to fail, got %s", taskFail.Status)
	}
	afterFailDir, err := svc.checkpoints.Get("cp-mkdir-fail")
	if err != nil || afterFailDir.Status != checkpoint.StatusInterrupted {
		t.Fatalf("expected checkpoint rolled back to StatusInterrupted after MkdirAll failure, got %+v err=%v", afterFailDir, err)
	}

	// 3. Occupy both queue workers so the resume task stays StatusQueued, then test:
	//    (a) duplicate concurrent ResumeTaskCheckpoint is rejected,
	//    (b) cancelling while still StatusQueued rolls status back from in_progress -> interrupted and releases claim!
	releaseWorkers := make(chan struct{})
	workersStarted := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		if _, sErr := svc.queue.Submit("test_blocker", "blocker", func(ctx context.Context, _ taskqueue.Reporter) (any, error) {
			workersStarted <- struct{}{}
			select {
			case <-releaseWorkers:
			case <-ctx.Done():
			}
			return nil, nil
		}); sErr != nil {
			t.Fatal(sErr)
		}
	}
	<-workersStarted
	<-workersStarted
	defer close(releaseWorkers)

	cpQueued := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            "cp-queued-cancel",
		Kind:          checkpoint.KindPayloadExtract,
		Title:         "queued cancel test",
		InputPath:     built.OutputPath,
		OutputDir:     filepath.Join(root, "out-queued"),
		Status:        checkpoint.StatusInterrupted,
		Steps:         []checkpoint.StepRecord{{Key: "boot", Label: "boot.img", Status: checkpoint.StepPending}},
	}
	if err := svc.checkpoints.Save(cpQueued); err != nil {
		t.Fatal(err)
	}

	first := svc.ResumeTaskCheckpoint("cp-queued-cancel")
	if !first.OK {
		t.Fatalf("expected first ResumeTaskCheckpoint to enqueue, got %+v", first)
	}
	// Duplicate resume while first is queued/active MUST be rejected!
	dup := svc.ResumeTaskCheckpoint("cp-queued-cancel")
	if dup.OK || dup.Error == nil || dup.Error.Code != apperr.CodeStateSaveFailed {
		t.Fatalf("expected duplicate ResumeTaskCheckpoint rejected with CodeStateSaveFailed, got %+v", dup)
	}
	// Cancel while still StatusQueued!
	cancelRes := svc.CancelTask(first.Data)
	if !cancelRes.OK {
		t.Fatalf("CancelTask failed: %+v", cancelRes)
	}
	afterCancel, err := svc.checkpoints.Get("cp-queued-cancel")
	if err != nil || afterCancel.Status != checkpoint.StatusInterrupted {
		t.Fatalf("expected queued-cancelled checkpoint rolled back to StatusInterrupted, got %+v err=%v", afterCancel, err)
	}
	// Because active claim was released on queued cancel, resuming again MUST succeed!
	again := svc.ResumeTaskCheckpoint("cp-queued-cancel")
	if !again.OK {
		t.Fatalf("expected checkpoint to be resumable again after queued cancel rollback, got %+v", again)
	}
	_ = svc.CancelTask(again.Data)
}

func TestBatch88SchemePartitionValidationResumeAndVerify(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 scheme"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	validYAML := `schema_version: 1
meta:
  name: "分区名校验"
  author: "test"
  description: "partition name validation"
pipeline:
  - step: run_command
    params:
      cmd: "cmd.exe"
      args: ["/c", "echo", "ok"]
`
	validHashes := inspectApprovedCmdHashes(t, svc, "", validYAML)
	for _, badPart := range []string{"../evil", `..\evil`, "a/b", `a\b`, "CON", "NUL", "part:1"} {
		res := svc.RunSchemePipeline(SchemeRunRequest{
			RawYAML:               validYAML,
			Partitions:            []string{badPart},
			ConfirmRunCommand:     true,
			ApprovedCommandHashes: validHashes,
		})
		if res.OK || res.Error == nil || res.Error.Code != apperr.CodeInvalidPath {
			t.Fatalf("expected CodeInvalidPath for req.Partitions=%q, got %+v", badPart, res)
		}
	}

	badStepYAML := `schema_version: 1
meta:
  name: "步骤分区名校验"
  author: "test"
  description: "literal step partition validation"
pipeline:
  - step: unpack_image
    params:
      partition: "../escape"
`
	resStep := svc.RunSchemePipeline(SchemeRunRequest{RawYAML: badStepYAML})
	if resStep.OK || resStep.Error == nil || resStep.Error.Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath for literal step partition '../escape', got %+v", resStep)
	}

	// Test multi-step same-file resume verification (resolveVerifiedSchemeSteps):
	workDir := filepath.Join(root, "work")
	_ = os.MkdirAll(workDir, 0o755)
	propFile := filepath.Join(workDir, "build.prop")
	v1 := []byte("ro.a=1\n")
	v2 := []byte("ro.a=1\nro.b=2\n")
	_ = os.WriteFile(propFile, v2, 0o644)
	sum1 := sha256.Sum256(v1)
	sum2 := sha256.Sum256(v2)
	h1 := hex.EncodeToString(sum1[:])
	h2 := hex.EncodeToString(sum2[:])

	dirBytes, dirDigest, _ := dirInventoryDigest(workDir)
	dirSHA := "dir:" + dirDigest
	stepsIntact := []checkpoint.StepRecord{
		{Key: "step-01-unpack_image", Status: checkpoint.StepCompleted, OutputPath: workDir, BytesWritten: dirBytes, SHA256: dirSHA},
		{Key: "step-02-edit_prop", Status: checkpoint.StepCompleted, OutputPath: propFile, BytesWritten: int64(len(v1)), SHA256: h1},
		{Key: "step-03-edit_prop", Status: checkpoint.StepCompleted, OutputPath: propFile, BytesWritten: int64(len(v2)), SHA256: h2},
		{Key: "step-04-repack_image", Status: checkpoint.StepFailed},
	}
	verified := resolveVerifiedSchemeSteps(stepsIntact, true)
	if _, ok := verified["step-02-edit_prop"]; !ok {
		t.Fatalf("step-02-edit_prop should remain verified when later step-03-edit_prop overwrote same OutputPath and matches disk")
	}
	if _, ok := verified["step-03-edit_prop"]; !ok {
		t.Fatalf("step-03-edit_prop should remain verified")
	}

	// Now corrupt build.prop externally -> BOTH step-02 and step-03 (and any subsequent completed step) must be invalidated!
	_ = os.WriteFile(propFile, []byte("TAMPERED\n"), 0o644)
	stepsTampered := []checkpoint.StepRecord{
		{Key: "step-01-unpack_image", Status: checkpoint.StepCompleted, OutputPath: workDir, BytesWritten: dirBytes, SHA256: dirSHA},
		{Key: "step-02-edit_prop", Status: checkpoint.StepCompleted, OutputPath: propFile, BytesWritten: int64(len(v1)), SHA256: h1},
		{Key: "step-03-edit_prop", Status: checkpoint.StepCompleted, OutputPath: propFile, BytesWritten: int64(len(v2)), SHA256: h2},
		{Key: "step-04-run_command", Status: checkpoint.StepCompleted},
	}
	verifiedTampered := resolveVerifiedSchemeSteps(stepsTampered, true)
	if _, ok := verifiedTampered["step-02-edit_prop"]; ok {
		t.Fatalf("step-02-edit_prop must be invalidated when shared OutputPath is tampered")
	}
	if _, ok := verifiedTampered["step-03-edit_prop"]; ok {
		t.Fatalf("step-03-edit_prop must be invalidated when shared OutputPath is tampered")
	}
	if _, ok := verifiedTampered["step-04-run_command"]; ok {
		t.Fatalf("step-04-run_command must be causally invalidated when earlier step-02 was invalidated")
	}

	// Test execSchemeVerifyByReunpack fails closed (never silently passes with 0 verified partitions).
	tgzPath := buildSyntheticFastbootTGZ(t, filepath.Join(root, "pkg.tgz"), map[string][]byte{
		"rom/images/other.img": []byte("dummy"),
	})
	sctx := &scheme.StepContext{
		State: &scheme.PipelineState{
			RepackedPackagePath:   tgzPath,
			RepackedPackageFormat: "fastboot_tgz",
			PackageMembers:        map[string]string{},
			PartitionSlots: map[string]scheme.PartitionSlot{
				"cust": {Partition: "cust", RepackedImage: filepath.Join(root, "cust.img")},
			},
		},
	}
	_, _, vErr := svc.execSchemeVerifyByReunpack(context.Background(), svc.settingsMgr.Get(), sctx, root)
	if vErr == nil || apperr.ToPublic(vErr).Code != apperr.CodeVerifyUnpackFailed {
		t.Fatalf("expected CodeVerifyUnpackFailed when 0 replaced slots match archive, got %v", vErr)
	}
}

func TestBatch88SemanticAndDebloatCanonicalProjectLock(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	workTree := filepath.Join(root, "worktree")
	_ = os.MkdirAll(filepath.Join(workTree, "fonts"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "fonts", "Main.ttf"), append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{0x11}, 32)...), 0o644)
	newOTF := filepath.Join(root, "new.otf")
	_ = os.WriteFile(newOTF, append([]byte("OTTO"), bytes.Repeat([]byte{0x22}, 32)...), 0o644)

	canonTree, err := canonicalDir(workTree)
	if err != nil {
		t.Fatal(err)
	}
	// Hold project lock on canonical path; ReplaceWorkTreeFont (called with non-clean path) must block until released!
	unlock := svc.lockProject(canonTree)
	done := make(chan Response[any], 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		nonClean := workTree + string(os.PathSeparator) + "."
		r := svc.ReplaceWorkTreeFont(nonClean, "fonts/Main.ttf", newOTF)
		if !r.OK {
			done <- Response[any]{OK: false, Error: r.Error}
			return
		}
		done <- Response[any]{OK: true}
	}()

	select {
	case <-done:
		unlock()
		t.Fatal("ReplaceWorkTreeFont did not wait for canonical project lock!")
	case <-time.After(120 * time.Millisecond):
		// Expected: blocked on canonical project lock.
	}
	unlock()

	select {
	case r := <-done:
		if !r.OK {
			t.Fatalf("ReplaceWorkTreeFont failed after lock release: %+v", r.Error)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReplaceWorkTreeFont did not complete after lock release")
	}
	wg.Wait()
}
