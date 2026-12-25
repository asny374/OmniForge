//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func TestBatch57ROMLookupNamingTemplateAndWorkspaceStorageSafeDelete(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "自选 工程目录")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Offline ROM lookup & naming template preview.
	lookup := svc.InspectROMIdentifier("polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz")
	if !lookup.OK || !lookup.Data.Recognized || lookup.Data.ModelCode != "polaris" || lookup.Data.RegionCode != "CN" {
		t.Fatalf("InspectROMIdentifier failed: %+v", lookup)
	}
	previewName := svc.PreviewOutputNameTemplate("{model}_{version}_{region}_{format}", lookup.Data.RawInput, "script")
	if !previewName.OK || previewName.Data != "polaris_V12.5.1.0.QDGCNXM_CN_script" {
		t.Fatalf("PreviewOutputNameTemplate unexpected: %+v", previewName)
	}

	// 2. Apply custom OutputNameTemplate in global settings.
	cur := svc.GetBootstrapState().Data.Settings
	cur.Paths.OutputNameTemplate = "{model}_{version}_{region}_{format}"
	if upd := svc.UpdateSettings(cur); !upd.OK {
		t.Fatalf("UpdateSettings failed: %+v", upd.Error)
	}

	// 3. Preview a realistically named Xiaomi fastboot archive -> ROMInfo auto-populated.
	archivePath := filepath.Join(root, "polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz")
	writeP1Archive(t, archivePath, map[string][]byte{
		"rom/flash_all.bat":     []byte("@echo off\r\nfastboot flash cust images\\cust.img\r\n"),
		"rom/images/cust.img":   []byte("original cust bytes"),
		"rom/images/boot.img":   []byte("original boot bytes"),
	})
	prevTask := waitImageTestTask(t, svc, svc.PreviewFastboot(archivePath))
	if prevTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("PreviewFastboot failed: %+v", prevTask.PublicError)
	}
	prev := prevTask.ResultData.(fastboot.Preview)
	if prev.ROMInfo == nil || prev.ROMInfo.ModelCode != "polaris" || prev.ROMInfo.Version != "V12.5.1.0.QDGCNXM" {
		t.Fatalf("Preview.ROMInfo not populated: %+v", prev.ROMInfo)
	}

	newCustPath := filepath.Join(root, "修改 cust.img")
	writeP1Fixture(t, newCustPath, []byte("updated cust payload for batch57"))
	changes := []fastboot.Replacement{{Member: "rom/images/cust.img", Source: newCustPath}}

	// 4. Verify naming template is applied to BOTH .tgz and fastboot_script exports.
	tgzTask := waitImageTestTask(t, svc, svc.RepackFastboot(prevTask.ID, changes, output, true))
	if tgzTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RepackFastboot failed: %+v", tgzTask.PublicError)
	}
	tgzExport := tgzTask.ResultData.(fastbootRepackExport)
	if filepath.Base(tgzExport.ArchivePath) != "polaris_V12.5.1.0.QDGCNXM_CN_tgz.tgz" {
		t.Fatalf("tgz export did not apply OutputNameTemplate: %s", tgzExport.ArchivePath)
	}

	scriptTask := waitImageTestTask(t, svc, svc.ExportFastbootScriptPackage(prevTask.ID, changes, output, true, nil, false))
	if scriptTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ExportFastbootScriptPackage failed: %+v", scriptTask.PublicError)
	}
	scriptExport := scriptTask.ResultData.(fastbootRepackExport)
	if filepath.Base(scriptExport.PackageDir) != "polaris_V12.5.1.0.QDGCNXM_CN_script" {
		t.Fatalf("script export did not apply OutputNameTemplate: %s", scriptExport.PackageDir)
	}

	// 5. Workspace storage inventory reports both directories accurately.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 2 || storage.Data.TotalBytes <= 0 {
		t.Fatalf("ListWorkspaceStorage unexpected: %+v", storage)
	}
	scriptRootDir := filepath.Dir(scriptExport.PackageDir)
	var foundScript *WorkspaceStorageItem
	for i := range storage.Data.Items {
		if strings.EqualFold(storage.Data.Items[i].Path, scriptRootDir) {
			it := storage.Data.Items[i]
			foundScript = &it
			break
		}
	}
	if foundScript == nil || foundScript.SizeBytes <= 0 || foundScript.FileCount < 3 {
		t.Fatalf("script export dir missing from storage inventory: %+v", storage.Data.Items)
	}

	// 6. Deleting an unowned external directory must be strictly blocked.
	externalDir := filepath.Join(root, "外部 普通文件夹")
	if err := os.MkdirAll(externalDir, 0755); err != nil {
		t.Fatal(err)
	}
	blocked := svc.DeleteWorkspaceItem(externalDir)
	if blocked.OK || blocked.Error == nil || blocked.Error.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected external directory deletion to be blocked: %+v", blocked)
	}
	if _, err := os.Stat(externalDir); err != nil {
		t.Fatalf("external directory was removed despite block: %v", err)
	}

	// 7. Deleting the owned script export directory removes it cleanly, drops TotalBytes, and logs freedBytes.
	afterDel := svc.DeleteWorkspaceItem(scriptRootDir)
	if !afterDel.OK {
		t.Fatalf("DeleteWorkspaceItem failed: %+v", afterDel.Error)
	}
	if _, err := os.Stat(scriptRootDir); !os.IsNotExist(err) {
		t.Fatalf("deleted workspace dir still exists: %v", err)
	}
	if afterDel.Data.ItemCount != storage.Data.ItemCount-1 || afterDel.Data.TotalBytes != storage.Data.TotalBytes-foundScript.SizeBytes {
		t.Fatalf("storage summary did not reflect freed bytes: before=%d/%d after=%d/%d",
			storage.Data.ItemCount, storage.Data.TotalBytes, afterDel.Data.ItemCount, afterDel.Data.TotalBytes)
	}
	logs := svc.QueryAppLogs(applog.Filter{Keyword: "已删除工程/产物目录", Limit: 10})
	if !logs.OK || len(logs.Data) == 0 || !strings.Contains(logs.Data[0].Detail, "freedBytes=") {
		t.Fatalf("missing deletion audit log: %+v", logs)
	}
}
