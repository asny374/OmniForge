package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootPreviewExtractAndUnpack(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	output := filepath.Join(t.TempDir(), "自选 工程")
	source := filepath.Join(t.TempDir(), "小米 测试包.tar.gz")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	image, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	original := writeFastbootFixture(t, source, image, "original", true)
	task := partitionTestTask(t, svc, svc.PreviewFastboot(source))
	preview, ok := task.ResultData.(fastboot.Preview)
	if task.Status != taskqueue.StatusSucceeded || !ok || len(preview.Images) != 2 ||
		preview.Images[1].Member != "样本/images/vendor.img" || preview.Images[1].Bytes != int64(len(image)) ||
		!preview.Images[1].Sparse || preview.Images[1].LogicalBytes != 16<<20 {
		t.Fatalf("unexpected fastboot preview: %+v", task)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("preview created an output directory: %v", err)
	}

	extract := partitionTestTask(t, svc, svc.ExtractFastbootImage(task.ID, preview.Images[1].Member, output))
	result, ok := extract.ResultData.(fastbootExport)
	if extract.Status != taskqueue.StatusSucceeded || !ok || result.Filesystem != "ext4" ||
		pathIdentity(filepath.Dir(result.OutputDir)) != pathIdentity(output) {
		t.Fatalf("fastboot extract failed: %+v", extract)
	}
	if got, err := os.ReadFile(result.ImagePath); err != nil || !bytes.Equal(got, image) {
		t.Fatalf("extracted image differs: %v", err)
	}
	if entries, err := os.ReadDir(result.OutputDir); err != nil || len(entries) != 1 {
		t.Fatalf("unselected files were extracted: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("the source archive was modified: %v", err)
	}

	unpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(result.ImagePath, output))
	part, ok := unpack.ResultData.(imgengine.UnpackResult)
	if unpack.Status != taskqueue.StatusSucceeded || !ok || part.Filesystem != "ext4" {
		t.Fatalf("imported image could not be unpacked: %+v", unpack)
	}
	unsafe := partitionTestTask(t, svc, svc.RepackFastboot(task.ID, []fastboot.Replacement{
		{Member: preview.Images[1].Member, Source: result.ImagePath},
	}, output))
	if unsafe.Status != taskqueue.StatusFailed {
		t.Fatalf("archive containing an unsafe path was repacked: %+v", unsafe)
	}

	changed := writeFastbootFixture(t, source, image, "updated!", true)
	failed := partitionTestTask(t, svc, svc.ExtractFastbootImage(task.ID, preview.Images[1].Member, output))
	if failed.Status != taskqueue.StatusFailed {
		t.Fatalf("extract accepted an archive changed after preview: %+v", failed)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 2 {
		t.Fatalf("failed extraction left files behind: %v, %v", entries, err)
	}

	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("factory reset failed: %+v", reset.Error)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 0 {
		t.Fatalf("factory reset left an imported project: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, changed) {
		t.Fatalf("factory reset did not preserve the source archive: %v", err)
	}
}

func TestFastbootRepackUsesEditedExt4AndPreservesArchive(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	output := filepath.Join(t.TempDir(), "外部 成品")
	source := filepath.Join(t.TempDir(), "小米 线刷包.tgz")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	image, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	original := writeFastbootFixture(t, source, image, "unchanged script", false)
	preview := partitionTestTask(t, svc, svc.PreviewFastboot(source))
	const vendor = "样本/images/vendor.img"
	const boot = "样本/images/boot.img"
	const vbmeta = "样本/images/vbmeta.img"
	const system = "样本/images/system.img"
	keyFile := filepath.Join(t.TempDir(), "选定公钥.avbpubkey")
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key := avb.EncodePublicKey(&rsaKey.PublicKey)
	if err := os.WriteFile(keyFile, key, 0644); err != nil {
		t.Fatal(err)
	}
	anchor, err := avb.ReadTrustAnchor(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	trust := svc.CheckFastbootTrust(preview.ID, anchor)
	if !trust.OK || len(trust.Data.Entries) != 1 || trust.Data.Entries[0].Status != "unchecked" {
		t.Fatalf("unsigned fixture gained trust: %+v", trust)
	}
	key[511] ^= 1
	if err := os.WriteFile(keyFile, key, 0644); err != nil {
		t.Fatal(err)
	}
	if result := svc.AuditFastbootHashesWithTrust(preview.ID, output, &anchor); result.OK {
		t.Fatal("modified key was accepted for an existing selection")
	}
	key[511] ^= 1
	if err := os.WriteFile(keyFile, key, 0644); err != nil {
		t.Fatal(err)
	}
	auditTask := partitionTestTask(t, svc, svc.AuditFastbootHashesWithTrust(preview.ID, output, &anchor))
	audited, ok := auditTask.ResultData.(archiveHashExport)
	if !ok || len(audited.Entries) != 3 || audited.Entries[0].Status != "match" || audited.Entries[1].Status != "match" ||
		audited.Entries[2].Kind != "hashtree" || audited.Entries[2].Status != "match" ||
		audited.ArchiveSHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) ||
		len(audited.Metadata.VBMeta) == 0 || len(audited.Metadata.References) == 0 ||
		audited.Trust == nil || audited.Trust.AnchorSHA256 != anchor.SHA256 {
		t.Fatalf("original Raw and Sparse audits failed: %+v", auditTask)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 0 {
		t.Fatalf("digest audit left scratch files: %v, %v", entries, err)
	}
	extract := partitionTestTask(t, svc, svc.ExtractFastbootImage(preview.ID, vendor, output))
	imported, ok := extract.ResultData.(fastbootExport)
	if !ok {
		t.Fatalf("extract failed: %+v", extract)
	}
	unpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(imported.ImagePath, output))
	part, ok := unpack.ResultData.(imgengine.UnpackResult)
	if !ok {
		t.Fatalf("unpack failed: %+v", unpack)
	}
	prop := filepath.Join(part.WorkTreeDir, "build.prop")
	read := svc.ReadProp(part.WorkTreeDir, prop)
	if !read.OK {
		t.Fatalf("read property failed: %+v", read)
	}
	edited := svc.EditProp(part.WorkTreeDir, prop, read.Data.SHA256, propedit.Edit{Line: 1, Key: "ro.test", Value: "edited"})
	if !edited.OK {
		t.Fatalf("edit failed: %+v", edited)
	}
	imageTask := partitionTestTask(t, svc, svc.RepackExt4(part.WorkTreeDir))
	partition, ok := imageTask.ResultData.(ext4Export)
	if !ok {
		t.Fatalf("ext4 repack failed: %+v", imageTask)
	}
	raw := filepath.Join(t.TempDir(), "替换 boot.img")
	if err := os.WriteFile(raw, []byte("new boot contents"), 0644); err != nil {
		t.Fatal(err)
	}
	systemCopy := filepath.Join(t.TempDir(), "替换 system.img")
	systemImage, _ := fixtureSystemHashtree()
	systemImage[0] ^= 1
	if err := os.WriteFile(systemCopy, systemImage, 0644); err != nil {
		t.Fatal(err)
	}
	changes := []fastboot.Replacement{
		{Member: vendor, Source: partition.ImagePath}, {Member: boot, Source: raw}, {Member: system, Source: systemCopy},
	}
	bad := partitionTestTask(t, svc, svc.RepackFastboot(preview.ID, []fastboot.Replacement{{Member: vendor, Source: raw}}, output))
	if bad.Status != taskqueue.StatusFailed {
		t.Fatalf("repack accepted a Raw replacement for Sparse ext4: %+v", bad)
	}
	vbmetaImage := filepath.Join(t.TempDir(), "vbmeta.img")
	if err := os.WriteFile(vbmetaImage, fixtureVBMeta(t, 3, image), 0644); err != nil {
		t.Fatal(err)
	}
	vbmetaReplacement := fastboot.Replacement{Member: vbmeta, Source: vbmetaImage}
	rollback := partitionTestTask(t, svc, svc.RepackFastboot(preview.ID, []fastboot.Replacement{vbmetaReplacement}, output))
	if rollback.Status != taskqueue.StatusSucceeded {
		t.Fatalf("repack with lower rollback index failed: %+v", rollback)
	}
	if rb := rollback.ResultData.(fastbootRepackExport).AVB.Rollback; len(rb) != 1 || rb[0].Result != "decreased" {
		t.Fatalf("expected rollback decrease to be reported advisably: %+v", rb)
	}
	if err := os.WriteFile(vbmetaImage, fixtureVBMeta(t, 5, image), 0644); err != nil {
		t.Fatal(err)
	}
	changes = append(changes, vbmetaReplacement)
	final := partitionTestTask(t, svc, svc.RepackFastbootWithTrust(preview.ID, changes, output, &anchor))
	exported, ok := final.ResultData.(fastbootRepackExport)
	if !ok || len(exported.Changes) != 4 || exported.PreservedScripts != 3 ||
		len(exported.ChecksumUpdates) != 3 || exported.VerifiedMembers != exported.UnchangedMembers+6 {
		t.Fatalf("whole-archive repack failed: %+v", final)
	}
	checksumNotices := strings.Join(exported.Unchecked, "\n")
	if !strings.Contains(checksumNotices, "样本/images/sparsecrclist.txt") ||
		strings.Contains(checksumNotices, "样本/md5sum.xml") ||
		strings.Contains(checksumNotices, "orphan/md5sum.xml") {
		t.Fatalf("incorrectly scoped manufacturer checksums: %s", checksumNotices)
	}
	if len(exported.AVB.Affected) != 3 ||
		len(exported.AVB.Rollback) != 1 || exported.AVB.Rollback[0].Result != "not_decreased" ||
		exported.AVB.Rollback[0].After != 5 || exported.AVB.BeforeTrust == nil || exported.AVB.AfterTrust == nil ||
		exported.AVB.AfterTrust.AnchorSHA256 != anchor.SHA256 {
		t.Fatalf("AVB report missing affected images or rollback comparison: %+v", exported.AVB)
	}
	digests := exported.AVB.Hashes
	if len(digests.Entries) != 3 || digests.Entries[0].Status != "mismatch" ||
		digests.Entries[1].Status != "mismatch" || digests.Entries[2].Status != "mismatch" ||
		digests.Entries[2].Member != system || digests.ArchiveSHA256 != exported.SHA256 {
		t.Fatalf("AVB report did not record changed partition digests: %+v", digests)
	}
	inspection := partitionTestTask(t, svc, svc.InspectPartitionAVB(vbmetaImage))
	if inspection.Status != taskqueue.StatusSucceeded {
		t.Fatalf("standalone AVB inspection failed: %+v", inspection)
	}
	if pathIdentity(filepath.Dir(exported.OutputDir)) != pathIdentity(output) ||
		pathIdentity(filepath.Dir(exported.ReportDir)) != pathIdentity(filepath.Join(dataRoot, "fastboot-reports")) {
		t.Fatalf("repack returned unexpected locations: %+v", exported)
	}
	packed, err := os.ReadFile(exported.ArchivePath)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(packed)) != exported.SHA256 {
		t.Fatalf("repack hash differs: %v", err)
	}
	if _, err := os.Stat(exported.ReportPath); err != nil {
		t.Fatal(err)
	}
	readback := readRepackedMembers(t, packed)
	wantCRC, wantMD5 := fixtureFastbootChecksums([]byte("new boot contents"))
	if !bytes.Equal(readback["样本/images/crclist.txt"], wantCRC) || !bytes.Equal(readback["样本/md5sum.xml"], wantMD5) ||
		string(readback["样本/images/sparsecrclist.txt"]) != "SPARSECRC-LIST\r\nvendor 0x1234 2\r\n" {
		t.Fatal("factory checksum manifests differ after readback")
	}
	ext4Bytes, err := os.ReadFile(partition.ImagePath)
	if err != nil || !bytes.Equal(readback["./"+vendor], ext4Bytes) ||
		string(readback[boot]) != "new boot contents" ||
		string(readback["样本/flash_all.bat"]) != "unchanged script" ||
		string(readback["orphan/images/orphan.img"]) != "no neighboring flash_all script" {
		t.Fatalf("repacked archive did not preserve or replace expected members: %v", err)
	}
	reopened := partitionTestTask(t, svc, svc.PreviewFastboot(exported.ArchivePath))
	copyOut := partitionTestTask(t, svc, svc.ExtractFastbootImage(reopened.ID, vendor, output))
	recovered, ok := copyOut.ResultData.(fastbootExport)
	if !ok {
		t.Fatalf("repacked partition extraction failed: %+v", copyOut)
	}
	outTree := partitionTestTask(t, svc, svc.UnpackPartitionTo(recovered.ImagePath, output))
	verified, ok := outTree.ResultData.(imgengine.UnpackResult)
	if !ok {
		t.Fatalf("unpacking the repacked partition failed: %+v", outTree)
	}
	content, err := os.ReadFile(filepath.Join(verified.WorkTreeDir, "build.prop"))
	if err != nil || string(content) != "ro.test=edited\n" {
		t.Fatalf("edited property was not retained: %q (%v)", content, err)
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatalf("factory reset failed: %+v", reset.Error)
	}
	for _, dir := range []string{exported.OutputDir, exported.ReportDir, audited.ReportDir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("factory reset left repack artifacts: %s (%v)", dir, err)
		}
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("original archive was not retained: %v", err)
	}
	if got, err := os.ReadFile(keyFile); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("separately supplied public key was not retained: %v", err)
	}
}

func readRepackedMembers(t *testing.T, packed []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	content := make(map[string][]byte)
	reader := tar.NewReader(gz)
	for {
		head, err := reader.Next()
		if err == io.EOF {
			return content
		}
		if err != nil {
			t.Fatal(err)
		}
		content[head.Name], err = io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if head.Name == "样本/flash_all.bat" && (head.Mode != 0755 || head.PAXRecords["comment"] != "fixture") {
			t.Fatalf("script metadata changed: %+v", head)
		}
	}
}

func writeFastbootFixture(t *testing.T, source string, image []byte, script string, addUnsafe bool) []byte {
	t.Helper()
	var output bytes.Buffer
	gz := gzip.NewWriter(&output)
	writer := tar.NewWriter(gz)
	type member struct {
		name string
		body []byte
	}
	members := []member{
		{"./样本/images/vendor.img", image},
		{"样本/images/super.img", []byte("test super candidate")},
		{"样本/flash_all.bat", []byte(script)},
		{"orphan/images/orphan.img", []byte("no neighboring flash_all script")},
	}
	if addUnsafe {
		members = append(members, member{"样本/images/../../ignored.img", []byte("outside member")})
	} else {
		systemImage, _ := fixtureSystemHashtree()
		crcList, md5List := fixtureFastbootChecksums([]byte("old boot"))
		members = append(members, member{"样本/images/boot.img", []byte("old boot")},
			member{"样本/images/system.img", systemImage},
			member{"样本/images/vbmeta.img", fixtureVBMeta(t, 4, image)},
			member{"样本/flash_all_lock.bat", []byte("locked script")},
			member{"样本/flash_all_except_storage.sh", []byte("storage script")},
			member{"样本/md5sum.xml", md5List},
			member{"样本/images/crclist.txt", crcList},
			member{"样本/images/sparsecrclist.txt", []byte("SPARSECRC-LIST\r\nvendor 0x1234 2\r\n")},
			member{"orphan/md5sum.xml", []byte("<root><digests/></root>")})
	}
	for _, file := range members {
		header := &tar.Header{Name: file.name, Size: int64(len(file.body)), Mode: 0644}
		if file.name == "样本/flash_all.bat" {
			header.Mode = 0755
			header.PAXRecords = map[string]string{"comment": "fixture"}
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(file.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, output.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func fixtureFastbootChecksums(boot []byte) ([]byte, []byte) {
	crc := fmt.Appendf(nil, "CRC-LIST\r\nboot %#x\r\nmisc 0x1234\r\n", crc32.ChecksumIEEE(boot))
	md5XML := fmt.Appendf(nil, "<?xml version=\"1.0\" ?>\r\n<root><digests>\r\n"+
		"  <digest hash=\"md5\" name=\"boot.img\"> %x </digest>\r\n"+
		"  <digest name=\"crclist.txt\" hash=\"md5\">%x</digest>\r\n"+
		"  <digest hash=\"md5\" name=\"other.img\">00000000000000000000000000000000</digest>\r\n"+
		"</digests></root>\r\n", md5.Sum(boot), md5.Sum(crc))
	return crc, md5XML
}

func fixtureVBMeta(t *testing.T, index uint64, encoded []byte) []byte {
	t.Helper()
	return fixtureVBMetaForSparsePartition(t, index, "vendor", encoded)
}

func fixtureVBMetaForSparsePartition(t *testing.T, index uint64, partition string, encoded []byte) []byte {
	t.Helper()
	logical, err := sparse.OpenReaderAt(context.Background(), bytes.NewReader(encoded), int64(len(encoded)))
	if err != nil || logical == nil {
		t.Fatalf("could not read fixture Sparse partition: %v", err)
	}
	var descriptors []byte
	for _, part := range []struct {
		name  string
		input io.Reader
		bytes int64
	}{
		{partition, io.NewSectionReader(logical, 0, logical.Size()), logical.Size()},
		{"boot", bytes.NewBufferString("old boot"), 8},
	} {
		salt := []byte("test salt")
		digest := sha256.New()
		_, _ = digest.Write(salt)
		if _, err := io.Copy(digest, part.input); err != nil {
			t.Fatal(err)
		}
		size := (116 + len(part.name) + len(salt) + digest.Size() + 7) &^ 7
		desc := make([]byte, 16+size)
		binary.BigEndian.PutUint64(desc, 2)
		binary.BigEndian.PutUint64(desc[8:], uint64(size))
		binary.BigEndian.PutUint64(desc[16:], uint64(part.bytes))
		copy(desc[24:], "sha256")
		binary.BigEndian.PutUint32(desc[56:], uint32(len(part.name)))
		binary.BigEndian.PutUint32(desc[60:], uint32(len(salt)))
		binary.BigEndian.PutUint32(desc[64:], uint32(digest.Size()))
		position := 132
		position += copy(desc[position:], part.name)
		position += copy(desc[position:], salt)
		copy(desc[position:], digest.Sum(nil))
		descriptors = append(descriptors, desc...)
	}
	_, treeDesc := fixtureSystemHashtree()
	descriptors = append(descriptors, treeDesc...)
	auxSize := (len(descriptors) + 63) &^ 63
	data := make([]byte, 256+auxSize)
	copy(data, "AVB0")
	binary.BigEndian.PutUint32(data[4:], 1)
	binary.BigEndian.PutUint64(data[20:], uint64(auxSize))
	binary.BigEndian.PutUint64(data[104:], uint64(len(descriptors)))
	binary.BigEndian.PutUint64(data[112:], index)
	copy(data[256:], descriptors)
	return data
}

func fixtureSystemHashtree() ([]byte, []byte) {
	const block = 4096
	const partition = "system"
	salt := []byte("system fixture")
	image := make([]byte, 4*block)
	data, tree := image[:3*block], image[3*block:]
	for i := range data {
		data[i] = byte(i%31 + 1)
	}
	digest := func(p []byte) [32]byte {
		return sha256.Sum256(append(append([]byte(nil), salt...), p...))
	}
	for i := 0; i < 3; i++ {
		sum := digest(data[i*block : (i+1)*block])
		copy(tree[i*32:], sum[:])
	}
	root := digest(tree)
	bodySize := (164 + len(partition) + len(salt) + len(root) + 7) &^ 7
	desc := make([]byte, 16+bodySize)
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	put64(desc, 1)
	put64(desc[8:], uint64(bodySize))
	put32(desc[16:], 1)
	put64(desc[20:], uint64(len(data)))
	put64(desc[28:], uint64(len(data)))
	put64(desc[36:], uint64(len(tree)))
	put32(desc[44:], block)
	put32(desc[48:], block)
	copy(desc[72:], "sha256")
	put32(desc[104:], uint32(len(partition)))
	put32(desc[108:], uint32(len(salt)))
	put32(desc[112:], uint32(len(root)))
	cursor := 180
	cursor += copy(desc[cursor:], partition)
	cursor += copy(desc[cursor:], salt)
	copy(desc[cursor:], root[:])
	return image, desc
}
