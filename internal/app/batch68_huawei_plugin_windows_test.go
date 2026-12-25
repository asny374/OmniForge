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

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/huawei"
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/taskqueue"
)

func createTestHuaweiUpdateApp(t *testing.T, dest string, bootData, systemData []byte) {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(make([]byte, 92)) // standard leading padding
	for seq, item := range []struct {
		name string
		data []byte
	}{
		{"BOOT", bootData},
		{"SYSTEM", systemData},
	} {
		chunks := (len(item.data) + 4095) / 4096
		hdrLen := uint32(98 + chunks*2)
		var hdr [98]byte
		binary.LittleEndian.PutUint32(hdr[0:4], huawei.UpdateAppMagic)
		binary.LittleEndian.PutUint32(hdr[4:8], hdrLen)
		binary.LittleEndian.PutUint32(hdr[8:12], 1)
		copy(hdr[12:20], "HW-TEST")
		binary.LittleEndian.PutUint32(hdr[20:24], uint32(seq+1))
		binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(item.data)))
		copy(hdr[28:44], "2024.10.01")
		copy(hdr[44:60], "08:00:00")
		copy(hdr[60:92], item.name)
		binary.LittleEndian.PutUint16(hdr[94:96], 4096)
		buf.Write(hdr[:])
		for c := 0; c < chunks; c++ {
			s := c * 4096
			e := s + 4096
			if e > len(item.data) {
				e = len(item.data)
			}
			var crcLE [2]byte
			binary.LittleEndian.PutUint16(crcLE[:], huawei.CRC16X25(item.data[s:e]))
			buf.Write(crcLE[:])
		}
		buf.Write(item.data)
		if rem := buf.Len() % 4; rem != 0 {
			buf.Write(make([]byte, 4-rem))
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestBatch68HuaweiUpdateAppPluginReadOnlyExtractAndReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "华为 提取 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Compile the REAL cmd/plugins/huawei-updateapp standalone plugin into <dataRoot>/plugins/.
	pluginBin := filepath.Join(dataRoot, "plugins", "huawei-updateapp.exe")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command(goBin, "build", "-mod=vendor", "-o", pluginBin, "./cmd/plugins/huawei-updateapp")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("compile real huawei-updateapp plugin failed: %v\n%s", err, string(out))
	}

	// 2. Service.ListPlugins discovers huawei-updateapp.exe as StatusReady.
	listed := svc.ListPlugins()
	if !listed.OK {
		t.Fatalf("ListPlugins failed: %+v", listed.Error)
	}
	var pluginID string
	for _, p := range listed.Data.Plugins {
		if p.Status == pluginhost.StatusReady && strings.Contains(p.FileName, "huawei-updateapp") {
			pluginID = p.ID
			break
		}
	}
	if pluginID == "" {
		t.Fatalf("huawei-updateapp plugin not discovered: %+v", listed.Data.Plugins)
	}

	// 3. Create synthetic UPDATE.APP under Chinese+space path.
	bootBytes := bytes.Repeat([]byte("HUAWEI_BOOT_PAYLOAD_"), 400)
	sysBytes := bytes.Repeat([]byte("HUAWEI_SYS_PAYLOAD_"), 300)
	srcApp := filepath.Join(root, "华为 固件包", "UPDATE.APP")
	createTestHuaweiUpdateApp(t, srcApp, bootBytes, sysBytes)

	// 4. Plugin task: inspect
	inspTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "inspect",
		InputPath:  srcApp,
		OutputRoot: outputRoot,
	}))
	if inspTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("huawei inspect failed: %+v", inspTask.PublicError)
	}
	inspExp := inspTask.ResultData.(PluginRunExport)
	if inspExp.Result.Metadata["totalEntries"] != float64(2) || inspExp.Result.Metadata["crcFailedCount"] != float64(0) {
		t.Fatalf("unexpected inspect metadata: %+v", inspExp.Result.Metadata)
	}

	// 5. Plugin task: selective extract ("BOOT" only)
	extTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "extract",
		InputPath:  srcApp,
		OutputRoot: outputRoot,
		ParamsJSON: `{"partitions": ["BOOT"], "verify_crc": true}`,
	}))
	if extTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("huawei extract failed: %+v", extTask.PublicError)
	}
	extExp := extTask.ResultData.(PluginRunExport)
	gotBoot, err := os.ReadFile(filepath.Join(extExp.OutputDir, "images", "BOOT.img"))
	if err != nil || !bytes.Equal(gotBoot, bootBytes) {
		t.Fatalf("extracted BOOT.img mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(extExp.OutputDir, "images", "SYSTEM.img")); !os.IsNotExist(err) {
		t.Fatalf("filtered extraction should not extract SYSTEM.img")
	}

	// 6. Read-only spec boundary: repack is explicitly rejected with OF-1003.
	repackTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   pluginID,
		TaskType:   "repack",
		InputPath:  extExp.OutputDir,
		OutputRoot: outputRoot,
	}))
	if repackTask.Status != taskqueue.StatusFailed || repackTask.PublicError == nil || repackTask.PublicError.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("expected OF-1003 for unsupported repack on read-only Huawei plugin, got %+v", repackTask)
	}

	// 7. FactoryReset cleans plugin outputs and reports while keeping plugins/huawei-updateapp.exe.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(pluginBin); err != nil {
		t.Fatalf("FactoryReset removed installed plugin binary: %v", err)
	}
	if _, err := os.Stat(extExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not clean plugin output dir: %v", err)
	}
}
