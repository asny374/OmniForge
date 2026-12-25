package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func TestUpdateChainAgainstAvbtool(t *testing.T) {
	base := os.Getenv("OMNIFORGE_AVB_CHAIN_GOLDEN_DIR")
	if base == "" {
		t.Skip("set OMNIFORGE_AVB_CHAIN_GOLDEN_DIR")
	}
	path := func(n string) string { return filepath.Join(base, n) }
	read := func(n string) []byte {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "临时 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	parent, err := avb.ReadTrustAnchor(path("anchor47.avbpubkey"))
	if err != nil {
		t.Fatal(err)
	}
	child, err := avb.ReadTrustAnchor(path("child48.pub"))
	if err != nil {
		t.Fatal(err)
	}
	key := svc.SaveAVBKey(path("qa.pem"), parent.SHA256)
	if !key.OK {
		t.Fatal(key.Error)
	}
	source := path("chain48-before.img")
	payload := path("child48.img")
	run := func(src, name, img, sha string) taskqueue.TaskSnapshot {
		return partitionTestTask(t, svc, svc.UpdateVBMetaChainKey(src, name, img, sha, key.Data.Path, parent.SHA256, root))
	}
	const name = "vbmeta_system"
	task := run(source, name, payload, child.SHA256)
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatal(task.PublicError)
	}
	result := task.ResultData.(avbSignExport)
	if !bytes.Equal(read(result.ImagePath), read(path("chain48-after.img"))) || result.HashUpdate.Kind != "chain" || result.HashUpdate.OriginalDigest != parent.SHA256 || result.HashUpdate.ReplacementDigest != child.SHA256 {
		t.Fatal("chain output differs from avbtool")
	}
	bad := read(payload)
	bad[300] ^= 1
	corrupt := filepath.Join(root, "损坏.img")
	if err := os.WriteFile(corrupt, bad, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][4]string{{source, name, corrupt, child.SHA256}, {source, name, payload, parent.SHA256}, {source, "missing", payload, child.SHA256}, {result.ImagePath, name, payload, child.SHA256}, {source, name, source, parent.SHA256}} {
		if got := run(tc[0], tc[1], tc[2], tc[3]); got.Status != taskqueue.StatusFailed {
			t.Fatal(tc)
		}
	}
	original := filepath.Join(root, "原子镜像.img")
	if _, err := avb.SignStandalone(context.Background(), payload, path("qa.pem"), parent.SHA256, original, nil); err != nil {
		t.Fatal(err)
	}
	const vb = "rom/images/vbmeta.img"
	const sub = "rom/images/vbmeta_system.img"
	archive := filepath.Join(root, "双链 测试.tgz")
	writeP1Archive(t, archive, map[string][]byte{vb: read(source), sub: read(original), "rom/images/vbmeta_vendor.img": read(original), "rom/images/product.img": read(path("product47.img"))})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(archive))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatal(preview.PublicError)
	}
	selected := filepath.Join(root, "替换 子镜像.img")
	changes := []fastboot.Replacement{{Member: sub, Source: selected}}
	sign := func(anchor string) Response[string] {
		return svc.SignFastbootChainRepair(preview.ID, changes, sub, vb, key.Data.Path, parent.SHA256, root, anchor)
	}
	writeP1Fixture(t, selected, read(corrupt))
	if partitionTestTask(t, svc, sign(child.Path)).Status != taskqueue.StatusFailed {
		t.Fatal("invalid child signature accepted")
	}
	writeP1Fixture(t, selected, read(payload))
	if partitionTestTask(t, svc, svc.SignFastbootHashRepair(preview.ID, changes, sub, vb, key.Data.Path, parent.SHA256, root)).Status != taskqueue.StatusFailed ||
		partitionTestTask(t, svc, sign(parent.Path)).Status != taskqueue.StatusFailed {
		t.Fatal("child trust not enforced")
	}
	signed := partitionTestTask(t, svc, sign(child.Path))
	if signed.Status != taskqueue.StatusSucceeded {
		t.Fatal(signed.PublicError)
	}
	output := signed.ResultData.(avbSignExport)
	if !bytes.Equal(read(output.ImagePath), read(path("chain48-after.img"))) {
		t.Fatal("chain signature differs")
	}
	changes = append(changes, fastboot.Replacement{Member: vb, Source: output.ImagePath})
	exported := waitImageTestTask(t, svc, svc.RepackFastbootWithTrust(preview.ID, changes, root, &parent))
	if exported.Status != taskqueue.StatusSucceeded {
		t.Fatal(exported.PublicError)
	}
	if exported.ResultData.(fastbootRepackExport).VerifiedMembers != 5 {
		t.Fatal("incomplete verification")
	}
}
