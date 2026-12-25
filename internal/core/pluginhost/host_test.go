package pluginhost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

const testPluginMainSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type taskMsg struct {
	Type            string         ` + "`json:\"type\"`" + `
	ProtocolVersion int            ` + "`json:\"protocol_version\"`" + `
	TaskID          string         ` + "`json:\"task_id\"`" + `
	TaskType        string         ` + "`json:\"task_type\"`" + `
	InputPath       string         ` + "`json:\"input_path\"`" + `
	OutputDir       string         ` + "`json:\"output_dir\"`" + `
	Params          map[string]any ` + "`json:\"params\"`" + `
}

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	exe, _ := os.Executable()
	base := strings.ToLower(filepath.Base(exe))

	if strings.Contains(base, "mismatch") {
		emit(map[string]any{
			"type":             "manifest",
			"protocol_version": 99,
			"name":             "Future Protocol Plugin",
			"version":          "9.0.0",
			"format_features":  []string{"*.future"},
		})
		return
	}

	emit(map[string]any{
		"type":             "manifest",
		"protocol_version": 1,
		"name":             "Mock Vendor Plugin",
		"version":          "1.2.3",
		"description":      "Test JSON Lines vendor plugin",
		"format_features":  []string{"*.tar.md5", "*.ofp"},
		"supported_tasks":  []string{"inspect", "unpack"},
	})

	if os.Getenv("OMNIFORGE_PLUGIN_MODE") == "manifest" {
		return
	}

	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return
	}
	var task taskMsg
	if err := json.Unmarshal(sc.Bytes(), &task); err != nil {
		emit(map[string]any{"type": "error", "code": "OF-6002", "message": "invalid task json"})
		os.Exit(1)
	}

	if strings.Contains(base, "crash") {
		fmt.Fprintln(os.Stderr, "simulated plugin panic details")
		os.Exit(2)
	}
	if strings.Contains(base, "timeout") {
		time.Sleep(30 * time.Second)
		return
	}
	if strings.Contains(base, "report_err") {
		emit(map[string]any{
			"type":    "error",
			"code":    "OF-1004",
			"message": "输入固件校验失败（模拟插件报错）",
			"detail":  "bad magic",
		})
		os.Exit(1)
	}

	emit(map[string]any{"type": "progress", "percent": 35, "message": "正在读取输入文件"})
	inBytes, err := os.ReadFile(task.InputPath)
	if err != nil {
		emit(map[string]any{"type": "error", "code": "OF-1002", "message": "插件无法读取输入路径"})
		os.Exit(1)
	}
	emit(map[string]any{"type": "progress", "percent": 80, "message": "正在写入解包产物"})
	outFile := filepath.Join(task.OutputDir, "解包 结果.txt")
	if err := os.WriteFile(outFile, append([]byte("PROCESSED:"), inBytes...), 0644); err != nil {
		emit(map[string]any{"type": "error", "code": "OF-9004", "message": "插件无法写入输出文件"})
		os.Exit(1)
	}
	emit(map[string]any{
		"type":      "result",
		"artifacts": []string{outFile},
		"summary":   fmt.Sprintf("已处理 %d 字节", len(inBytes)),
	})
}
`

func buildMockPluginBinary(t *testing.T, dir string) string {
	t.Helper()
	srcDir := filepath.Join(dir, "mocksrc")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(testPluginMainSource), 0644); err != nil {
		t.Fatal(err)
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	outBin := filepath.Join(dir, "mock_base")
	if runtime.GOOS == "windows" {
		outBin += ".exe"
	}
	cmd := exec.Command(goBin, "build", "-o", outBin, srcFile)
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to compile mock plugin: %v\n%s", err, string(out))
	}
	return outBin
}

func copyBinary(t *testing.T, src, dst string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestPluginHostDiscoverRunMismatchCrashTimeoutAndPayloadCap(t *testing.T) {
	root := filepath.Join(t.TempDir(), "插件 宿主 测试")
	pluginsDir := filepath.Join(root, "plugins")
	baseBin := buildMockPluginBinary(t, root)

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	okBin := copyBinary(t, baseBin, filepath.Join(pluginsDir, "正常 插件"+ext))
	mismatchBin := copyBinary(t, baseBin, filepath.Join(pluginsDir, "mismatch 插件"+ext))
	crashBin := copyBinary(t, baseBin, filepath.Join(pluginsDir, "crash 插件"+ext))
	timeoutBin := copyBinary(t, baseBin, filepath.Join(pluginsDir, "timeout 插件"+ext))
	errBin := copyBinary(t, baseBin, filepath.Join(pluginsDir, "report_err 插件"+ext))

	logger, err := applog.New(applog.Config{LogDir: filepath.Join(root, "logs"), MinLevel: applog.LevelDebug})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close() })

	host := NewHost([]string{pluginsDir}, logger)

	// 1. Discover probes all 5 executables cleanly without crashing host; mismatch is flagged OF-6002.
	found, err := host.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(found) != 5 {
		t.Fatalf("expected 5 discovered plugins, got %d: %+v", len(found), found)
	}
	byPath := make(map[string]PluginInfo, len(found))
	for _, p := range found {
		byPath[strings.ToLower(p.BinaryPath)] = p
	}
	if byPath[strings.ToLower(okBin)].Status != StatusReady {
		t.Fatalf("expected okBin ready, got %+v", byPath[strings.ToLower(okBin)])
	}
	if mm := byPath[strings.ToLower(mismatchBin)]; mm.Status != StatusProtocolMismatch || mm.ErrorCode != apperr.CodePluginProtocolMismatch {
		t.Fatalf("expected mismatchBin protocol_mismatch / OF-6002, got %+v", mm)
	}

	// 2. Successful task run with Chinese+space input & output paths + progress callbacks.
	inputFile := filepath.Join(root, "输入 固件", "样本 包.ofp")
	if err := os.MkdirAll(filepath.Dir(inputFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputFile, []byte("hello-vendor-firmware"), 0644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(root, "输出 目录")

	var progressPcts []float64
	res, err := host.RunTask(context.Background(), okBin, TaskMessage{
		TaskID:    "t-ok-1",
		TaskType:  "unpack",
		InputPath: inputFile,
		OutputDir: outDir,
	}, 10*time.Second, func(p ProgressMessage) {
		progressPcts = append(progressPcts, p.Percent)
	})
	if err != nil {
		t.Fatalf("RunTask okBin failed: %v", err)
	}
	if len(progressPcts) != 2 || len(res.Result.Artifacts) != 1 {
		t.Fatalf("unexpected progress=%v result=%+v", progressPcts, res.Result)
	}
	artifactBytes, err := os.ReadFile(res.Result.Artifacts[0])
	if err != nil || string(artifactBytes) != "PROCESSED:hello-vendor-firmware" {
		t.Fatalf("unexpected artifact content: %q err=%v", string(artifactBytes), err)
	}

	// 3. Protocol mismatch is refused immediately with OF-6002 without running task.
	_, err = host.RunTask(context.Background(), mismatchBin, TaskMessage{
		TaskID:    "t-mm",
		TaskType:  "unpack",
		InputPath: inputFile,
		OutputDir: outDir,
	}, 5*time.Second, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodePluginProtocolMismatch {
		t.Fatalf("expected OF-6002 on mismatchBin, got %v", err)
	}

	// 4. Crash is isolated and reported as OF-6003 without exposing raw stderr to PublicError.
	_, err = host.RunTask(context.Background(), crashBin, TaskMessage{
		TaskID:    "t-crash",
		TaskType:  "unpack",
		InputPath: inputFile,
		OutputDir: outDir,
	}, 5*time.Second, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodePluginCrashed || strings.Contains(apperr.ToPublic(err).UserMessage, "simulated plugin panic") {
		t.Fatalf("expected sanitized OF-6003 on crashBin, got %v", err)
	}

	// 5. Timeout kills hung subprocess and returns OF-6003.
	_, err = host.RunTask(context.Background(), timeoutBin, TaskMessage{
		TaskID:    "t-timeout",
		TaskType:  "unpack",
		InputPath: inputFile,
		OutputDir: outDir,
	}, 500*time.Millisecond, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodePluginCrashed {
		t.Fatalf("expected OF-6003 on timeoutBin, got %v", err)
	}

	// 6. Structured plugin error preserves OF-xxxx code.
	_, err = host.RunTask(context.Background(), errBin, TaskMessage{
		TaskID:    "t-err",
		TaskType:  "unpack",
		InputPath: inputFile,
		OutputDir: outDir,
	}, 5*time.Second, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 on errBin, got %v", err)
	}

	// 7. Giant payload bytes in Params rejected by MarshalTask (paths-only invariant).
	_, err = MarshalTask(TaskMessage{
		TaskType:  "unpack",
		InputPath: inputFile,
		Params:    map[string]any{"raw_blob": strings.Repeat("A", MaxTaskPayloadBytes+1024)},
	})
	if err == nil || apperr.ToPublic(err).Code != apperr.CodePluginProtocolMismatch {
		t.Fatalf("expected OF-6002 when task payload exceeds 64 KiB, got %v", err)
	}
}
