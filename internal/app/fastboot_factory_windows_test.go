package app

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/taskqueue"
)

func TestFactoryFastbootWholeArchive(t *testing.T) {
	source := os.Getenv("OMNIFORGE_TEST_FACTORY_FASTBOOT")
	if source == "" {
		t.Skip("set OMNIFORGE_TEST_FACTORY_FASTBOOT to a factory Xiaomi fastboot archive")
	}
	root := t.TempDir()
	if parent := os.Getenv("OMNIFORGE_TEST_FACTORY_FASTBOOT_OUTPUT"); parent != "" {
		if err := os.MkdirAll(parent, 0755); err != nil {
			t.Fatal(err)
		}
		var err error
		root, err = os.MkdirTemp(parent, "原厂整包-")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("factory acceptance directory: %s", root)
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	out := filepath.Join(root, "自选 工程")
	wait := func(step string, request Response[string]) taskqueue.TaskSnapshot {
		t.Helper()
		if !request.OK {
			t.Fatalf("%s: %+v", step, request.Error)
		}
		start := time.Now()
		nextLog := start.Add(30 * time.Second)
		for time.Since(start) < 12*time.Minute {
			task, _ := svc.queue.Get(request.Data)
			switch task.Status {
			case taskqueue.StatusSucceeded:
				t.Logf("%s completed in %s", step, time.Since(start).Round(time.Second))
				return task
			case taskqueue.StatusFailed, taskqueue.StatusCancelled:
				t.Fatalf("%s: %+v", step, task.PublicError)
			}
			if time.Now().After(nextLog) {
				t.Logf("%s: %.0f%% after %s (%s)", step, task.Percent, time.Since(start).Round(time.Second), task.StageText)
				nextLog = nextLog.Add(30 * time.Second)
			}
			time.Sleep(250 * time.Millisecond)
		}
		_ = svc.queue.Cancel(request.Data)
		t.Fatalf("%s timed out", step)
		return taskqueue.TaskSnapshot{}
	}
	previewTask := wait("preview factory archive", svc.PreviewFastboot(source))
	preview := previewTask.ResultData.(fastboot.Preview)
	imageName := os.Getenv("OMNIFORGE_TEST_FACTORY_FASTBOOT_MEMBER")
	if imageName == "" {
		imageName = "cust.img"
	}
	var member string
	for _, image := range preview.Images {
		if strings.EqualFold(image.Name, imageName) {
			if member != "" {
				t.Fatalf("factory archive contains multiple %s members", imageName)
			}
			member = image.Member
		}
	}
	if member == "" {
		t.Fatalf("factory archive has no %s", imageName)
	}
	t.Logf("factory archive sha256=%s images=%d member=%s", preview.SHA256, len(preview.Images), member)
	if replacement := os.Getenv("OMNIFORGE_TEST_FACTORY_FASTBOOT_REPLACEMENT"); replacement != "" {
		settings := svc.settingsMgr.Get()
		settings.RepackDefaults.CompressionLevel = 1
		if result := svc.UpdateSettings(settings); !result.OK {
			t.Fatal(result.Error)
		}
		export := wait("sync and verify factory checksums", svc.RepackFastboot(previewTask.ID,
			[]fastboot.Replacement{{Member: member, Source: replacement}}, out, true)).ResultData.(fastbootRepackExport)
		if len(export.ChecksumUpdates) != 3 || len(export.Changes) != 1 ||
			export.VerifiedMembers != export.UnchangedMembers+3 || export.PreservedScripts < 3 {
			t.Fatalf("expected image CRC32, image MD5 and CRC list MD5: %+v", export.ChecksumUpdates)
		}
		t.Logf("verified archive=%s sha256=%s members=%d unchanged=%d scripts=%d report=%s",
			export.ArchivePath, export.SHA256, export.VerifiedMembers, export.UnchangedMembers, export.PreservedScripts, export.ReportPath)
		for _, update := range export.ChecksumUpdates {
			t.Logf("checksum %s %s %s %s -> %s", update.Manifest, update.Target, update.Algorithm, update.Before, update.After)
		}
		return
	}
	imported := wait("import factory partition", svc.ImportFastbootProject(previewTask.ID, []string{member}, out)).
		ResultData.(fastbootProjectStatus)
	if imported.SourceSHA256 != preview.SHA256 || len(imported.Images) != 1 || !imported.Images[0].Available {
		t.Fatalf("factory partition import mismatch: %+v", imported)
	}
	tree := wait("unpack cust filesystem", svc.UnpackPartitionTo(imported.Images[0].Path, imported.Directory)).
		ResultData.(imgengine.UnpackResult)
	if tree.Filesystem != "ext4" {
		t.Fatalf("cust is %s, expected ext4", tree.Filesystem)
	}
	var propPath string
	err = filepath.WalkDir(tree.WorkTreeDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && filepath.Ext(d.Name()) == ".prop" {
			propPath = p
			return fs.SkipAll
		}
		return err
	})
	if err != nil || propPath == "" {
		t.Fatalf("could not find a cust property file: %v", err)
	}
	relativeProp, err := filepath.Rel(tree.WorkTreeDir, propPath)
	if err != nil {
		t.Fatal(err)
	}
	before := svc.ReadProp(tree.WorkTreeDir, propPath)
	if !before.OK {
		t.Fatal(before.Error)
	}
	const marker = "ro.omniforge.acceptance"
	edited := svc.EditProp(tree.WorkTreeDir, propPath, before.Data.SHA256, propedit.Edit{Key: marker, Value: "polaris-roundtrip"})
	if !edited.OK {
		t.Fatal(edited.Error)
	}
	image := wait("repack cust filesystem", svc.RepackExt4(tree.WorkTreeDir)).ResultData.(ext4Export)
	replacements := []fastboot.Replacement{{Member: member, Source: image.ImagePath}}
	precheck := wait("precheck P2–P4", svc.PrecheckFastbootFilesystems(previewTask.ID, replacements, out)).
		ResultData.(fastbootFilesystemExport)
	if precheck.Blocked || len(precheck.Checks) == 0 {
		t.Fatalf("factory replacement did not pass filesystem precheck: %+v", precheck.Checks)
	}
	t.Logf("property=%s before=%s after=%s precheck=%s", relativeProp, before.Data.SHA256, edited.Data.SHA256, precheck.ReportPath)
	export := wait("export and verify whole archive", svc.RepackFastboot(previewTask.ID, replacements, out, true)).
		ResultData.(fastbootRepackExport)
	if len(export.Changes) != 1 || export.Changes[0].Member != member || export.PreservedScripts < 3 ||
		export.SourceSHA256 != preview.SHA256 || export.ArchivePath == "" {
		t.Fatalf("incomplete whole archive report: %+v", export)
	}
	t.Logf("export sha256=%s bytes=%d members=%d unchanged=%d scripts=%d report=%s",
		export.SHA256, export.SizeBytes, export.VerifiedMembers, export.UnchangedMembers, export.PreservedScripts, export.ReportPath)
	reopened := wait("reopen exported archive", svc.PreviewFastboot(export.ArchivePath))
	if round := reopened.ResultData.(fastboot.Preview); round.SHA256 != export.SHA256 || len(round.Images) != len(preview.Images) {
		t.Fatalf("reopened archive has a different fingerprint or image list")
	}
	recovered := wait("extract cust from exported archive", svc.ExtractFastbootImage(reopened.ID, member, out)).
		ResultData.(fastbootExport)
	for _, partition := range []string{imported.Images[0].Path, recovered.ImagePath} {
		file, err := os.Open(partition)
		if err != nil {
			t.Fatal(err)
		}
		md5sum, crc := md5.New(), crc32.NewIEEE()
		_, copyErr := io.Copy(io.MultiWriter(md5sum, crc), file)
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			t.Fatalf("could not verify cust checksums: %v %v", copyErr, closeErr)
		}
		t.Logf("cust checksums for %s md5=%x crc32=%#x", partition, md5sum.Sum(nil), crc.Sum32())
	}
	verified := wait("unpack exported cust", svc.UnpackPartitionTo(recovered.ImagePath, out)).ResultData.(imgengine.UnpackResult)
	after := svc.ReadProp(verified.WorkTreeDir, filepath.Join(verified.WorkTreeDir, relativeProp))
	if !after.OK || after.Data.SHA256 != edited.Data.SHA256 {
		t.Fatalf("edited property did not round-trip: %+v", after.Error)
	}
	original, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, original); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != preview.SHA256 {
		t.Fatalf("factory archive fingerprint changed: %v", err)
	}
}
