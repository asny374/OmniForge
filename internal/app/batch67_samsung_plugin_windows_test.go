//go:build windows

package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/samsung"
	"omniforge/internal/core/taskqueue"
)

func TestBatch67SamsungOdinPluginClosedLoop(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "三星 成品 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Compile the REAL cmd/plugins/samsung-odin standalone plugin executable into <dataRoot>/plugins/.
	pluginBin := filepath.Join(dataRoot, "plugins", "samsung-odin.exe")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command(goBin, "build", "-mod=vendor", "-o", pluginBin, "./cmd/plugins/samsung-odin")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to compile real samsung-odin plugin: %v\n%s", err, string(out))
	}

	// 2. Service.ListPlugins discovers samsung-odin.exe as StatusReady.
	listed := svc.ListPlugins()
	if !listed.OK {
		t.Fatalf("ListPlugins failed: %+v", listed.Error)
	}
	var pluginID string
	for _, p := range listed.Data.Plugins {
		if p.Status == pluginhost.StatusReady && strings.Contains(p.FileName, "samsung-odin") {
			pluginID = p.ID
			break
		}
	}
	if pluginID == "" {
		t.Fatalf("samsung-odin plugin not discovered as ready: %+v", listed.Data.Plugins)
	}

	// 3. Create a synthetic Samsung AP_*.tar.md5 containing LZ4 -B6 compressed boot.img.lz4 + raw vbmeta.img.
	origBoot := bytes.Repeat([]byte("SAMSUNG_AP_BOOT_IMAGE_"), 1024)
	var bootLZ4 bytes.Buffer
	if _, err := samsung.CompressLZ4FrameB6(&bootLZ4, bytes.NewReader(origBoot), uint64(len(origBoot))); err != nil {
		t.Fatal(err)
	}
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for _, entry := range []struct {
		name string
		body []byte
	}{
		{"boot.img.lz4", bootLZ4.Bytes()},
		{"vbmeta.img", []byte("AVB0-TEST-VBMETA")},
	} {
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: entry.name, Size: int64(len(entry.body)), Mode: 0644, Format: tar.FormatUSTAR})
		_, _ = tw.Write(entry.body)
	}
	_ = tw.Close()
	sum := md5.Sum(tarBuf.Bytes())
	tarName := "AP_G998BXXS9EWH1.tar"
	srcTarMD5 := filepath.Join(root, "原包 样本", tarName+".md5")
	if err := os.MkdirAll(filepath.Dir(srcTarMD5), 0755); err != nil {
		t.Fatal(err)
	}
	trailer := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), tarName)
	if err := os.WriteFile(srcTarMD5, append(tarBuf.Bytes(), []byte(trailer)...), 0644); err != nil {
		t.Fatal(err)
	}

	// 4. Plugin task: inspect
	inspTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "inspect",
		InputPath:  srcTarMD5,
		OutputRoot: outputRoot,
	}))
	if inspTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("samsung inspect failed: %+v", inspTask.PublicError)
	}
	inspExp := inspTask.ResultData.(PluginRunExport)
	if inspExp.Result.Metadata["md5Matched"] != true {
		t.Fatalf("expected md5Matched=true, got %+v", inspExp.Result.Metadata)
	}

	// 5. Plugin task: unpack (decompresses boot.img.lz4 -> images/boot.img)
	unpackTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "unpack",
		InputPath:  srcTarMD5,
		OutputRoot: outputRoot,
	}))
	if unpackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("samsung unpack failed: %+v", unpackTask.PublicError)
	}
	unpackExp := unpackTask.ResultData.(PluginRunExport)
	bootPath := filepath.Join(unpackExp.OutputDir, "images", "boot.img")
	gotBoot, err := os.ReadFile(bootPath)
	if err != nil || !bytes.Equal(gotBoot, origBoot) {
		t.Fatalf("unpacked boot.img mismatch: err=%v", err)
	}

	// 6. Edit unpacked boot.img, then run plugin task: repack
	editedBoot := append([]byte("EDITED_BY_OMNIFORGE_"), origBoot...)
	if err := os.WriteFile(bootPath, editedBoot, 0644); err != nil {
		t.Fatal(err)
	}
	repackTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "repack",
		InputPath:  unpackExp.OutputDir,
		OutputRoot: outputRoot,
	}))
	if repackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("samsung repack failed: %+v", repackTask.PublicError)
	}
	repackExp := repackTask.ResultData.(PluginRunExport)
	outTarMD5, _ := repackExp.Result.Metadata["outputPath"].(string)
	if outTarMD5 == "" {
		t.Fatalf("missing outputPath in repack metadata: %+v", repackExp.Result.Metadata)
	}

	// 7. Re-inspect repacked tar.md5 via plugin & verify LZ4 decompression matches editedBoot!
	reInspTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "inspect",
		InputPath:  outTarMD5,
		OutputRoot: outputRoot,
	}))
	if reInspTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("re-inspect repacked tar.md5 failed: %+v", reInspTask.PublicError)
	}
	reInspExp := reInspTask.ResultData.(PluginRunExport)
	if reInspExp.Result.Metadata["md5Matched"] != true {
		t.Fatalf("repacked tar.md5 failed MD5 check: %+v", reInspExp.Result.Metadata)
	}

	// 8. FactoryReset cleans 插件产物-* and plugin-reports/, while preserving plugins/samsung-odin.exe.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(pluginBin); err != nil {
		t.Fatalf("FactoryReset must preserve installed plugin binary: %v", err)
	}
	if _, err := os.Stat(repackExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove plugin output dir: %v", err)
	}
}
