package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestParentTreeUpdateAndP1AgainstAvbtool(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_PARENT_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_PARENT_GOLDEN_DIR to the avbtool parent fixtures")
	}
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	anchor, err := avb.ReadTrustAnchor(filepath.Join(fixtures, "anchor47.avbpubkey"))
	if err != nil {
		t.Fatal(err)
	}
	key := svc.SaveAVBKey(filepath.Join(fixtures, "qa.pem"), anchor.SHA256)
	if !key.OK {
		t.Fatal(key.Error)
	}
	read := func(path string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	checkParent := func(result avbSignExport, expected string) {
		t.Helper()
		if result.HashUpdate == nil || result.HashUpdate.Kind != "hashtree" || !result.HashUpdate.FooterVerified ||
			result.HashUpdate.Partition != "system" || result.After.SignatureStatus != "valid" ||
			!bytes.Equal(read(result.ImagePath), read(filepath.Join(fixtures, "parent47-"+expected))) {
			t.Fatalf("parent differs from avbtool %s: %+v", expected, result.HashUpdate)
		}
	}
	for _, algorithm := range []string{"sha1", "sha256", "sha512"} {
		for _, variant := range []string{"expected", "single"} {
			t.Run(algorithm+"/"+variant, func(t *testing.T) {
				parent := filepath.Join(fixtures, "parent47-"+algorithm+"-source.img")
				name := algorithm + "-" + variant + ".img"
				payload := filepath.Join(fixtures, name)
				task := partitionTestTask(t, svc, svc.UpdateVBMetaPartitionHash(parent, "system", payload, key.Data.Path, anchor.SHA256, t.TempDir()))
				if task.Status != taskqueue.StatusSucceeded {
					t.Fatal(task.PublicError)
				}
				checkParent(task.ResultData.(avbSignExport), name)
			})
		}
	}
	const system = "rom/images/system.img"
	const vbmeta = "rom/images/vbmeta.img"
	const product = "rom/images/product.img"
	t.Run("Sparse-P1", func(t *testing.T) {
		folder := t.TempDir()
		template := filepath.Join(folder, "稀疏 模板.img")
		if err := sparse.SparseFromFile(context.Background(), filepath.Join(fixtures, "sha256-source.img"), template, 4096, nil); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(folder, "稀疏包.tgz")
		writeP1Archive(t, archive, map[string][]byte{system: read(template), product: read(filepath.Join(fixtures, "product47.img")), vbmeta: read(filepath.Join(fixtures, "parent47-sha256-source.img"))})
		preview := waitImageTestTask(t, svc, svc.PreviewFastboot(archive))
		if preview.Status != taskqueue.StatusSucceeded {
			t.Fatal(preview.PublicError)
		}
		task := partitionTestTask(t, svc, svc.SignPartitionAVBSparseFooter(template, filepath.Join(fixtures, "expected.raw"), key.Data.Path, anchor.SHA256, folder))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatal(task.PublicError)
		}
		result := task.ResultData.(avbSignExport)
		if !result.Footer.Sparse || !result.Footer.TemplateSparse {
			t.Fatal("expected sparse template and output")
		}
		changes := []fastboot.Replacement{{Member: system, Source: result.ImagePath}}
		id, pre := runP1Test(t, svc, preview.ID, changes, folder, anchor)
		if !pre.Blocked || len(pre.HashRepairs) != 1 {
			t.Fatalf("missing repair %+v", pre)
		}
		parent := signP1Test(t, svc, id, key.Data.Path, anchor.SHA256, folder)
		checkParent(parent, "sha256-expected.img")
		changes = append(changes, fastboot.Replacement{Member: vbmeta, Source: parent.ImagePath})
		_, post := runP1Test(t, svc, preview.ID, changes, folder, anchor)
		if post.Blocked {
			t.Fatal(post.Checks)
		}
		exported := waitImageTestTask(t, svc, svc.RepackFastbootWithTrust(preview.ID, changes, folder, true, &anchor))
		if exported.Status != taskqueue.StatusSucceeded {
			t.Fatal(exported.PublicError)
		}
		if exported.ResultData.(fastbootRepackExport).VerifiedMembers != 4 {
			t.Fatal("incomplete sparse export")
		}
	})
	archive := filepath.Join(root, "测试 线刷包.tgz")
	writeP1Archive(t, archive, map[string][]byte{
		system:  read(filepath.Join(fixtures, "sha256-source.img")),
		product: read(filepath.Join(fixtures, "product47.img")),
		vbmeta:  read(filepath.Join(fixtures, "parent47-sha256-source.img")),
	})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(archive))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatal(preview.PublicError)
	}
	folder := filepath.Join(root, "自选 位置")
	payload := filepath.Join(root, "系统分区.img")
	changes := []fastboot.Replacement{{Member: system, Source: payload}}
	edited := read(filepath.Join(fixtures, "sha256-expected.img"))
	damaged := bytes.Clone(edited)
	damaged[10] ^= 1
	for _, bad := range [][]byte{damaged, read(filepath.Join(fixtures, "sha512-expected.img"))} {
		writeP1Fixture(t, payload, bad)
		_, report := runP1Test(t, svc, preview.ID, changes, folder, anchor)
		if !report.Blocked || len(report.HashRepairs) != 0 {
			t.Fatalf("unsafe tree suggested: %+v", report)
		}
		diagnosed := false
		for _, check := range report.Checks {
			if check.Kind == "hashtree" && check.Member == system && check.RepairIssue != "" {
				diagnosed = true
			}
		}
		if !diagnosed {
			t.Fatalf("missing reason: %+v", report.Checks)
		}
	}
	writeP1Fixture(t, payload, edited)
	preID, pre := runP1Test(t, svc, preview.ID, changes, folder, anchor)
	if !pre.Blocked || len(pre.HashRepairs) != 1 || pre.HashRepairs[0].Kind != "hashtree" {
		t.Fatalf("missing repair: %+v", pre)
	}
	writeP1Fixture(t, payload, damaged)
	stale := waitImageTestTask(t, svc, svc.SignFastbootHashRepair(preID, 0, key.Data.Path, anchor.SHA256, folder))
	if stale.Status != taskqueue.StatusFailed {
		t.Fatal("stale P1 payload accepted")
	}
	writeP1Fixture(t, payload, edited)
	result := signP1Test(t, svc, preID, key.Data.Path, anchor.SHA256, folder)
	checkParent(result, "sha256-expected.img")
	changes = append(changes, fastboot.Replacement{Member: vbmeta, Source: result.ImagePath})
	_, after := runP1Test(t, svc, preview.ID, changes, folder, anchor)
	if after.Blocked || len(after.HashRepairs) != 0 {
		t.Fatalf("failed after signing: %+v", after)
	}
	repacked := waitImageTestTask(t, svc, svc.RepackFastbootWithTrust(preview.ID, changes, folder, true, &anchor))
	if repacked.Status != taskqueue.StatusSucceeded {
		t.Fatal(repacked.PublicError)
	}
	exported := repacked.ResultData.(fastbootRepackExport)
	if exported.VerifiedMembers != 4 || exported.PreservedScripts != 1 {
		t.Fatalf("archive verification incomplete: %+v", exported.Changes)
	}
	checked := map[string]bool{}
	for _, hash := range exported.AVB.Hashes.Entries {
		if hash.VBMetaMember == vbmeta && hash.Kind == "hashtree" && hash.Status == "match" {
			checked[hash.Member] = true
		}
	}
	if !checked[system] || !checked[product] {
		t.Fatalf("missing parent tree checks: %+v", exported.AVB.Hashes)
	}
	// A second edit must use the currently selected parent and pin both files.
	changes[0].Source = filepath.Join(fixtures, "sha256-single.img")
	nextID, next := runP1Test(t, svc, preview.ID, changes, folder, anchor)
	if !next.Blocked || len(next.HashRepairs) != 1 || next.HashRepairs[0].Template != result.ImagePath {
		t.Fatalf("lost current parent template: %+v", next)
	}
	second := signP1Test(t, svc, nextID, key.Data.Path, anchor.SHA256, folder)
	checkParent(second, "sha256-single.img")
	changes[1].Source = second.ImagePath
	_, final := runP1Test(t, svc, preview.ID, changes, folder, anchor)
	if final.Blocked || len(final.HashRepairs) > 0 {
		t.Fatalf("second P1 repair failed: %+v", final.Checks)
	}
}
