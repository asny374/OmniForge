package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/sparse"
)

func TestWritableHeaderKeepsOnlyUnambiguousArchivePaths(t *testing.T) {
	if _, err := writableHeader(&tar.Header{
		Name: "rom/link", Typeflag: tar.TypeSymlink, Linkname: "./images/system.img",
	}); err != nil {
		t.Fatalf("ordinary internal link was rejected: %v", err)
	}
	for _, hdr := range []tar.Header{
		{Name: "rom/link", Typeflag: tar.TypeSymlink, Linkname: "redirect/../outside"},
		{Name: "rom/.. /external.img", Typeflag: tar.TypeReg},
		{Name: "rom/images/system.img:stream", Typeflag: tar.TypeReg},
	} {
		if _, err := writableHeader(&hdr); err == nil {
			t.Fatalf("accepted ambiguous header: %+v", hdr)
		}
	}
}

func TestFactoryChecksumSyncKeepsCRCWithConflictingBaseline(t *testing.T) {
	dir := t.TempDir()
	source, replacement, output := filepath.Join(dir, "source.tgz"), filepath.Join(dir, "boot.img"), filepath.Join(dir, "out.tgz")
	old, replacementBytes := []byte("original boot image"), []byte("replacement boot image")
	const image, crcPath, md5Path = "rom/images/boot.img", "rom/images/crclist.txt", "rom/md5sum.xml"
	crc := fmt.Sprintf("CRC-LIST\nboot %#x\n", crc32.ChecksumIEEE(old))
	md5List := fmt.Sprintf("<root><digests><digest name=\"boot.img\" hash=\"md5\">%x</digest>"+
		"<digest name=\"crclist.txt\" hash=\"md5\">00000000000000000000000000000000</digest></digests></root>", md5.Sum(old))
	writeChecksumTestArchive(t, source, map[string]string{image: string(old), crcPath: crc, md5Path: md5List, "rom/flash_all.bat": "rem fixture"})
	if err := os.WriteFile(replacement, replacementBytes, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	preview, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Repack(ctx, preview, []Replacement{{Member: image, Source: replacement}}, output, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.ChecksumUpdates) != 1 || result.ChecksumUpdates[0].Target != image ||
		!strings.Contains(strings.Join(result.Unchecked, "\n"), crcPath) {
		t.Fatalf("unexpected manufacturer checksum report: %+v %+v", result.ChecksumUpdates, result.Unchecked)
	}
	_, err = scan(ctx, output, nil, func(header *tar.Header, input io.Reader) error {
		if header.Name != crcPath && header.Name != md5Path {
			return nil
		}
		data, err := io.ReadAll(input)
		if err != nil {
			return err
		}
		want := crc
		if header.Name == md5Path {
			want = strings.Replace(md5List, fmt.Sprintf("%x", md5.Sum(old)), fmt.Sprintf("%x", md5.Sum(replacementBytes)), 1)
		}
		if string(data) != want {
			t.Errorf("%s bytes differ: %s", header.Name, data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFactoryChecksumSyncSparseCRC(t *testing.T) {
	const image, crcPath, md5Path = "rom/images/vendor.img", "rom/images/sparsecrclist.txt", "rom/md5sum.xml"
	oldRaw, nextRaw := bytes.Repeat([]byte("ab"), 4096), bytes.Repeat([]byte("cd"), 4096)
	makeSparse := func(payload []byte) string {
		var header [40]byte
		blocks := uint32(len(payload) / 4096)
		binary.LittleEndian.PutUint32(header[:4], sparse.Magic)
		binary.LittleEndian.PutUint16(header[4:6], 1)
		binary.LittleEndian.PutUint16(header[8:10], 28)
		binary.LittleEndian.PutUint16(header[10:12], 12)
		binary.LittleEndian.PutUint32(header[12:16], 4096)
		binary.LittleEndian.PutUint32(header[16:20], blocks)
		binary.LittleEndian.PutUint32(header[20:24], 1)
		binary.LittleEndian.PutUint16(header[28:30], sparse.ChunkTypeRaw)
		binary.LittleEndian.PutUint32(header[32:36], blocks)
		binary.LittleEndian.PutUint32(header[36:40], uint32(len(payload)+12))
		return string(header[:]) + string(payload)
	}
	for _, tc := range []struct {
		name     string
		count    int
		profile  bool
		wantSync bool
	}{{"valid baseline", 2, true, true}, {"wrong original count", 1, true, false}, {"unknown download limit", 2, false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			source, replacement, output := filepath.Join(dir, "source.tgz"), filepath.Join(dir, "vendor.img"), filepath.Join(dir, "out.tgz")
			makeCRC := func(raw []byte, count int) string {
				return fmt.Sprintf("SPARSECRC-LIST\r\nvendor  %#x\t %d\r\nsystem 0x1234 6\r\n", crc32.ChecksumIEEE(raw), count)
			}
			makeMD5 := func(crc string) string {
				return fmt.Sprintf("<root><digests><digest name=\"sparsecrclist.txt\" hash=\"md5\">%x</digest></digests></root>", md5.Sum([]byte(crc)))
			}
			oldCRC := makeCRC(oldRaw, tc.count)
			files := map[string]string{image: makeSparse(oldRaw), crcPath: oldCRC, md5Path: makeMD5(oldCRC), "rom/flash_all.sh": "fixture"}
			if tc.profile {
				files["rom/flash_gen_crc_list.py"] = "max_download_size = 8192\ncmdarg = './flash_gen_resparsecount' + ' -S ' + str(max_download_size)\n"
			}
			writeChecksumTestArchive(t, source, files)
			if err := os.WriteFile(replacement, []byte(makeSparse(nextRaw)), 0644); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			preview, err := Inspect(ctx, source, nil)
			if err != nil {
				t.Fatal(err)
			}
			result, err := RepackWithFilesystemRules(ctx, preview, []Replacement{{Member: image, Source: replacement}}, output, 1, nil, FilesystemRules{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantCRC, count := oldCRC, 0
			if tc.wantSync {
				wantCRC, count = makeCRC(nextRaw, 2), 2
			}
			if len(result.ChecksumUpdates) != count || strings.Contains(strings.Join(result.Unchecked, "\n"), crcPath) == tc.wantSync {
				t.Fatalf("unexpected Sparse report: %+v %+v", result.ChecksumUpdates, result.Unchecked)
			}
			if tc.wantSync && (result.ChecksumUpdates[0].DownloadLimit != 8192 || result.ChecksumUpdates[0].Entry != "vendor") {
				t.Fatalf("wrong Sparse calculation details: %+v", result.ChecksumUpdates)
			}
			if !tc.wantSync && len(result.ChecksumIssues) != 1 {
				t.Fatalf("missing Sparse diagnostic: %+v", result.ChecksumIssues)
			}
			wants := map[string]string{crcPath: wantCRC, md5Path: makeMD5(wantCRC)}
			_, err = scan(ctx, output, nil, func(header *tar.Header, input io.Reader) error {
				if want, found := wants[header.Name]; found {
					data, err := io.ReadAll(input)
					if err != nil {
						return err
					}
					if string(data) != want {
						t.Errorf("%s bytes differ: %q", header.Name, data)
					}
					delete(wants, header.Name)
				}
				return nil
			})
			if err != nil || len(wants) > 0 {
				t.Fatalf("could not read checksum manifests: %v", err)
			}
		})
	}
}

func writeChecksumTestArchive(t *testing.T, source string, files map[string]string) {
	t.Helper()
	f, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	compress := gzip.NewWriter(f)
	writer := tar.NewWriter(compress)
	for name, text := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(text))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(writer, text); err != nil {
			t.Fatal(err)
		}
	}
	for _, stream := range []io.Closer{writer, compress, f} {
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
