//go:build windows

package imgengine

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/executil"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/toolset"
)

var winTrapFiles = map[string]string{
	"lib/Foo.so":            "UPPER-FOO-CONTENT",
	"lib/foo.so":            "lower-foo-content",
	"dev/CON":               "reserved-con",
	"dev/PRN":               "reserved-prn",
	"dev/AUX":               "reserved-aux",
	"dev/NUL":               "reserved-nul",
	"dev/COM1":              "reserved-com1",
	"dev/LPT1":              "reserved-lpt1",
	"dev/CON.txt":           "reserved-con-ext",
	"edge/trail.":           "trailing-dot",
	"edge/space ":           "trailing-space",
	"chars/a<b>c:d|e?f*g":   "illegal-chars-1",
	`chars/quote"name.txt`:  "illegal-chars-quote",
}

func buildSyntheticExt4WithEntries(t *testing.T, eng *Engine, toolsDir string, entries map[string]string) string {
	t.Helper()
	stage := t.TempDir()
	tools, err := eng.tools.EnsureExt4Tools(toolsDir)
	if err != nil {
		t.Fatalf("EnsureExt4Tools: %v", err)
	}
	imgPath := filepath.Join(stage, "synthetic.img")
	if _, err := eng.runner.Run(context.Background(), executil.Request{
		BinaryPath: tools.E2fsprogsExe,
		WorkDir:    stage,
		Env:        toolset.DefaultEnv(),
		Args:       []string{"--unpin-program=mke2fs", "-F", "-q", "-t", "ext4", "-b", "4096", "-I", "256", "-m", "0", "-N", "256", "-O", "^has_journal,^metadata_csum_seed,^orphan_file", "synthetic.img", "1024"},
		Timeout:    time.Minute,
	}); err != nil {
		t.Fatalf("mke2fs: %v", err)
	}

	var script strings.Builder
	dirs := map[string]bool{"": true}
	idx := 0
	for rel, body := range entries {
		parts := strings.Split(rel, "/")
		cur := ""
		for i := 0; i < len(parts)-1; i++ {
			if cur == "" {
				cur = parts[i]
			} else {
				cur += "/" + parts[i]
			}
			if !dirs[cur] {
				dirs[cur] = true
				parent := "/"
				if slash := strings.LastIndex(cur, "/"); slash >= 0 {
					parent = "/" + cur[:slash]
				}
				fmt.Fprintf(&script, "cd %s\nmkdir %s\n", ext4ToolArg(parent), ext4ToolArg(parts[i]))
			}
		}
		idx++
		srcHost := filepath.Join(stage, fmt.Sprintf("payload_%d.bin", idx))
		if err := os.WriteFile(srcHost, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		parent := "/"
		base := rel
		if slash := strings.LastIndex(rel, "/"); slash >= 0 {
			parent = "/" + rel[:slash]
			base = rel[slash+1:]
		}
		fmt.Fprintf(&script, "cd %s\nwrite %s %s\n", ext4ToolArg(parent), ext4ToolArg(filepath.ToSlash(srcHost)), ext4ToolArg(base))
	}

	scriptPath := filepath.Join(stage, "build.txt")
	if err := os.WriteFile(scriptPath, []byte(script.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.runner.Run(context.Background(), executil.Request{
		BinaryPath:   tools.DebugfsExe,
		RetryDLLInit: true,
		WorkDir:      stage,
		Env:          toolset.DefaultEnv(),
		Args:         []string{"-w", "-f", "build.txt", "synthetic.img"},
		Timeout:      time.Minute,
	}); err != nil {
		t.Fatalf("debugfs: %v", err)
	}
	return imgPath
}

func buildSyntheticErofsFromTar(t *testing.T, eng *Engine, toolsDir string, entries map[string]string) string {
	t.Helper()
	stage := t.TempDir()
	erofsTools, err := eng.tools.EnsureErofsTools(toolsDir)
	if err != nil {
		t.Fatalf("EnsureErofsTools: %v", err)
	}
	tarPath := filepath.Join(stage, "input.tar")
	tf, err := os.Create(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(tf)
	dirs := map[string]bool{}
	now := time.Unix(1700000000, 0).UTC()
	for rel, body := range entries {
		parts := strings.Split(rel, "/")
		cur := ""
		for i := 0; i < len(parts)-1; i++ {
			if cur == "" {
				cur = parts[i]
			} else {
				cur += "/" + parts[i]
			}
			if !dirs[cur] {
				dirs[cur] = true
				if err := tw.WriteHeader(&tar.Header{
					Typeflag: tar.TypeDir,
					Name:     cur + "/",
					Mode:     0o755,
					ModTime:  now,
					Format:   tar.FormatPAX,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     rel,
			Size:     int64(len(body)),
			Mode:     0o644,
			ModTime:  now,
			Format:   tar.FormatPAX,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tf.Close(); err != nil {
		t.Fatal(err)
	}

	tmpDir := filepath.Join(stage, "tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	env := append(toolset.DefaultEnv(), "TMPDIR="+tmpDir, "TMP="+tmpDir, "TEMP="+tmpDir)
	imgPath := filepath.Join(stage, "synthetic_erofs.img")
	if _, err := eng.runner.Run(context.Background(), executil.Request{
		BinaryPath:   erofsTools.MkfsExe,
		RetryDLLInit: true,
		WorkDir:      stage,
		Env:          env,
		Args:         []string{"--tar=f", "synthetic_erofs.img", "input.tar"},
		Timeout:      time.Minute,
	}); err != nil {
		t.Fatalf("mkfs.erofs --tar=f: %v", err)
	}
	return imgPath
}

func TestWinFilenameTrapsExt4RoundTrip(t *testing.T) {
	eng := New(nil, nil, nil)
	toolsDir := filepath.Join(t.TempDir(), "tools")
	imgPath := buildSyntheticExt4WithEntries(t, eng, toolsDir, winTrapFiles)

	workRoot := t.TempDir()
	workDir := filepath.Join(workRoot, "work")
	ctxDir := filepath.Join(workRoot, "work.ctx")
	if _, err := eng.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:     imgPath,
		PartitionName: "system",
		WorkTreeDir:   workDir,
		ContextDir:    ctxDir,
		ToolsWorkDir:  toolsDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage ext4 with Windows filename traps failed: %v", err)
	}

	outImg := filepath.Join(workRoot, "repacked.img")
	if _, err := eng.RepackExt4(context.Background(), Ext4RepackRequest{
		WorkTreeDir: workDir,
		ContextDir:  ctxDir,
		OutputPath:  outImg,
		ToolsDir:    toolsDir,
	}, nil); err != nil {
		t.Fatalf("RepackExt4 with Windows filename traps failed: %v", err)
	}

	// Verify EVERY original filename & exact content survived intact inside the repacked ext4 image!
	f, err := os.Open(outImg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	fsys, err := ext4.Read(file.New(f, true), st.Size(), 0, 512)
	if err != nil {
		t.Fatalf("ext4.Read repacked: %v", err)
	}
	defer fsys.Close()

	for rel, wantBody := range winTrapFiles {
		rc, err := fsys.OpenFile(rel, os.O_RDONLY)
		if err != nil {
			t.Fatalf("missing original ext4 entry %q after roundtrip: %v", rel, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(got) != wantBody {
			t.Fatalf("ext4 entry %q content = %q, want %q", rel, string(got), wantBody)
		}
	}
}

func TestWinFilenameTrapsErofsRoundTrip(t *testing.T) {
	eng := New(nil, nil, nil)
	toolsDir := filepath.Join(t.TempDir(), "tools")
	imgPath := buildSyntheticErofsFromTar(t, eng, toolsDir, winTrapFiles)

	workRoot := t.TempDir()
	workDir := filepath.Join(workRoot, "work")
	ctxDir := filepath.Join(workRoot, "work.ctx")
	if _, err := eng.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:     imgPath,
		PartitionName: "system",
		WorkTreeDir:   workDir,
		ContextDir:    ctxDir,
		ToolsWorkDir:  toolsDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage EROFS with Windows filename traps failed: %v", err)
	}

	bundle, err := fsctx.Load(ctxDir)
	if err != nil {
		t.Fatalf("fsctx.Load: %v", err)
	}

	// Repack via WritePAXTar + mkfs.erofs --tar=f and read back via pure-Go go-erofs!
	var tarBuf bytes.Buffer
	if err := bundle.WritePAXTar(workDir, &tarBuf); err != nil {
		t.Fatalf("WritePAXTar failed: %v", err)
	}
	tarPath := filepath.Join(workRoot, "repack.tar")
	if err := os.WriteFile(tarPath, tarBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	erofsTools, err := eng.tools.EnsureErofsTools(toolsDir)
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := filepath.Join(workRoot, "tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	env := append(toolset.DefaultEnv(), "TMPDIR="+tmpDir, "TMP="+tmpDir, "TEMP="+tmpDir)
	outImg := filepath.Join(workRoot, "repacked_erofs.img")
	if _, err := eng.runner.Run(context.Background(), executil.Request{
		BinaryPath:   erofsTools.MkfsExe,
		RetryDLLInit: true,
		WorkDir:      workRoot,
		Env:          env,
		Args:         []string{"--tar=f", "repacked_erofs.img", "repack.tar"},
		Timeout:      time.Minute,
	}); err != nil {
		t.Fatalf("mkfs.erofs repack: %v", err)
	}

	ef, err := os.Open(outImg)
	if err != nil {
		t.Fatal(err)
	}
	defer ef.Close()
	efs, err := erofs.EroFS(ef)
	if err != nil {
		t.Fatalf("erofs.EroFS: %v", err)
	}
	for rel, wantBody := range winTrapFiles {
		rc, err := efs.Open(rel)
		if err != nil {
			t.Fatalf("missing original EROFS entry %q after roundtrip: %v", rel, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(got) != wantBody {
			t.Fatalf("EROFS entry %q content = %q, want %q", rel, string(got), wantBody)
		}
	}
}

func TestLongPathOver260CharsExt4RoundTrip(t *testing.T) {
	eng := New(nil, nil, nil)
	toolsDir := filepath.Join(t.TempDir(), "tools")

	// Build a deeply nested path so workDir + rel exceeds 285 characters on Windows
	deepRel := strings.Join([]string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"cccccccccccccccccccccccccccccccccccccccc",
		"dddddddddddddddddddddddddddddddddddddddd",
		"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		"long_target_file_name_for_ntfs_260_plus_check.prop",
	}, "/")
	entries := map[string]string{
		deepRel: "ro.longpath.test=ok\n",
	}
	imgPath := buildSyntheticExt4WithEntries(t, eng, toolsDir, entries)

	workRoot := t.TempDir()
	workDir := filepath.Join(workRoot, "work_tree_long_path_root")
	ctxDir := filepath.Join(workRoot, "work.ctx")
	fullExpected := filepath.Join(workDir, filepath.FromSlash(deepRel))
	if len(fullExpected) <= 260 {
		t.Fatalf("test setup expected path > 260 chars, got %d (%s)", len(fullExpected), fullExpected)
	}

	if _, err := eng.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:     imgPath,
		PartitionName: "system",
		WorkTreeDir:   workDir,
		ContextDir:    ctxDir,
		ToolsWorkDir:  toolsDir,
	}, nil); err != nil {
		t.Fatalf("UnpackImage >260 chars failed: %v", err)
	}

	// Edit the unpacked file directly
	hostLong := fullExpected
	if err := os.WriteFile(hostLong, []byte("ro.longpath.test=edited\n"), 0o644); err != nil {
		t.Fatalf("edit >260 char unpacked file failed: %v", err)
	}

	outImg := filepath.Join(workRoot, "repacked_long.img")
	if _, err := eng.RepackExt4(context.Background(), Ext4RepackRequest{
		WorkTreeDir: workDir,
		ContextDir:  ctxDir,
		OutputPath:  outImg,
		ToolsDir:    toolsDir,
	}, nil); err != nil {
		t.Fatalf("RepackExt4 >260 chars failed: %v", err)
	}

	f, err := os.Open(outImg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	fsys, err := ext4.Read(file.New(f, true), st.Size(), 0, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.Close()
	rc, err := fsys.OpenFile(deepRel, os.O_RDONLY)
	if err != nil {
		t.Fatalf("missing long path file after repack: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "ro.longpath.test=edited\n" {
		t.Fatalf("long path file content = %q, want edited", string(got))
	}
}
