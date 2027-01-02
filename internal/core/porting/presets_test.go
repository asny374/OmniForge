package porting

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinPortingPresetsCatalogCountAndB3Alias(t *testing.T) {
	presets := BuiltinPortingPresets()
	if len(presets) != 41 {
		t.Fatalf("expected 41 independent presets (42 entries counting B3 alias of F1), got %d", len(presets))
	}
	seen := make(map[string]bool)
	for _, p := range presets {
		if seen[p.ID] {
			t.Fatalf("duplicate preset ID %q", p.ID)
		}
		seen[p.ID] = true
		if p.Scenario == "" || p.SourceNote == "" || p.VerifiedStatus == "" {
			t.Fatalf("preset %s missing scenario/sourceNote/verifiedStatus", p.ID)
		}
	}
	// B3 must resolve to F1 (same implementation, no duplicate).
	f1, ok := FindBuiltinPortingPreset("F1")
	if !ok {
		t.Fatal("missing F1")
	}
	b3, ok := FindBuiltinPortingPreset("B3")
	if !ok || b3.ID != f1.ID {
		t.Fatalf("expected B3 to alias F1, got %+v (ok=%v)", b3, ok)
	}
	// H2 must honestly report unavailable (DTB/dtbo vs text fstab).
	h2, ok := FindBuiltinPortingPreset("H2")
	if !ok || h2.Available || h2.UnavailableReason == "" {
		t.Fatalf("expected H2 to be honestly marked unavailable with reason, got %+v", h2)
	}
	// B5 must be disabled hint template with empty command and explicit "资料未写清".
	b5, ok := FindBuiltinPortingPreset("B5")
	if !ok || len(b5.Cards) != 1 || b5.Cards[0].Enabled || cfgString(b5.Cards[0].Config, "command") != "" {
		t.Fatalf("expected B5 hint template disabled with empty command, got %+v", b5)
	}
	if !strings.Contains(b5.SourceNote, "资料未写清") {
		t.Fatalf("expected B5 source note to disclose 资料未写清, got %q", b5.SourceNote)
	}
	// J1 must NOT lose its forceadb presetId when applied to a board.
	b := Board{Name: "preset-apply-test", PortType: PortCrossBrand}
	res := ApplyPresetsToBoard(b, []string{"J1", "B3", "F1", "H2"})
	if len(res.AppliedIDs) != 2 { // J1 + F1 (B3 deduplicated; H2 unavailable warned)
		t.Fatalf("expected 2 applied presets (J1, F1), got %+v (warnings=%+v)", res.AppliedIDs, res.Warnings)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "H2") {
		t.Fatalf("expected explicit warning for unavailable H2, got %+v", res.Warnings)
	}
	if got := cfgString(res.Board.Cards[0].Config, "presetId"); got != "coloros_15_16" {
		t.Fatalf("J1 forceadb presetId was clobbered: got %q", got)
	}
	if got := cfgString(res.Board.Cards[0].Config, "portingPresetId"); got != "J1" {
		t.Fatalf("expected portingPresetId=J1, got %q", got)
	}
}

func cfgString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func TestN11FilePatchMissedTextReplaceAndDeleteNotSilent(t *testing.T) {
	tmp := t.TempDir()
	wt := filepath.Join(tmp, "work")
	if err := os.MkdirAll(filepath.Join(wt, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	origContent := []byte("alpha=1\nbeta=2\n")
	cfgFile := filepath.Join(wt, "etc", "sample.conf")
	if err := os.WriteFile(cfgFile, origContent, 0o644); err != nil {
		t.Fatal(err)
	}
	snaps, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}
	snap := snaps.Begin("b1", "c1", "n11")

	out, err := ApplyFilePatchesDetailed("", wt, []FilePatchRule{
		{Op: "text_replace", TargetRel: "etc/sample.conf", FindText: "NOT_PRESENT", ReplaceText: "X"},
		{Op: "delete_file", TargetRel: "etc/missing.xml"},
		{Op: "text_replace", TargetRel: "etc/no_such_file.conf", FindText: "a", ReplaceText: "b"},
	}, snaps, snap)
	if err != nil {
		t.Fatalf("ApplyFilePatchesDetailed unexpected error: %v", err)
	}
	if len(out.ChangedFiles) != 0 || out.AppliedCount != 0 {
		t.Fatalf("expected 0 changed files when all rules miss, got %+v", out)
	}
	if len(out.MissedRules) != 3 {
		t.Fatalf("expected 3 explicit missed rules, got %+v", out.MissedRules)
	}
	got, _ := os.ReadFile(cfgFile)
	if !bytes.Equal(got, origContent) {
		t.Fatalf("missed text_replace must not modify file")
	}
}

func TestN9RecipeImportPreviewWarnsEnabledScriptCommand(t *testing.T) {
	cScript := NewCard(CardModifyScript, ColModify)
	cScript.Title = "自定义后处理"
	cScript.Enabled = true
	cScript.Config["command"] = "Remove-Item -Recurse C:\\test"
	rec, _ := BuildBoardRecipe(Board{Name: "含脚本配方", Cards: []Card{cScript}}, "alice", "add script")

	prev := PreviewRecipeImport(nil, rec)
	if len(prev.ScriptWarnings) != 1 {
		t.Fatalf("expected 1 script warning, got %+v", prev.ScriptWarnings)
	}
	if !prev.ScriptWarnings[0].Enabled || prev.ScriptWarnings[0].Command != "Remove-Item -Recurse C:\\test" {
		t.Fatalf("unexpected script warning detail: %+v", prev.ScriptWarnings[0])
	}
	joined := strings.Join(prev.Warnings, "\n")
	if !strings.Contains(joined, "Remove-Item -Recurse C:\\test") {
		t.Fatalf("expected preview warnings to surface exact script command, got %q", joined)
	}
}

func TestC1DefaultPropChoiceDeviceIdentityBaseAndVersionDonor(t *testing.T) {
	cases := []struct {
		group string
		key   string
		want  string
	}{
		{"system/build.prop", "ro.product.model", "base"},
		{"system/build.prop", "ro.product.device", "base"},
		{"system/build.prop", "ro.product.mod_device", "base"},
		{"system/build.prop", "ro.build.fingerprint", "base"},
		{"system/build.prop", "ro.product.build.fingerprint", "base"},
		{"system/build.prop", "ro.build.version.release", "donor"},
		{"system/build.prop", "ro.build.version.incremental", "donor"},
		{"system/build.prop", "ro.mi.os.version.name", "donor"},
		{"vendor/build.prop", "ro.build.version.release", "base"},
	}
	for _, tc := range cases {
		if got := DefaultPropChoice(tc.group, tc.key, true, true); got != tc.want {
			t.Errorf("DefaultPropChoice(%q, %q) = %q, want %q", tc.group, tc.key, got, tc.want)
		}
	}
}

func TestN1DirectoryOpsDeleteDirCopyDirMoveAndByteExactRollback(t *testing.T) {
	tmp := t.TempDir()
	donor := filepath.Join(tmp, "donor")
	target := filepath.Join(tmp, "target")
	snaps, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}

	// Setup A2 target directories (3 exist, 1 missing to test explicit missed reporting)
	f1 := filepath.Join(target, "product", "etc", "displayconfig", "dc.xml")
	f2 := filepath.Join(target, "product", "etc", "disp_param", "dp.bin")
	f3 := filepath.Join(target, "vendor", "etc", "displayconfig", "vdc.xml")
	fboSrc := filepath.Join(target, "system", "bin", "fbo_daemon")
	for p, body := range map[string]string{
		f1:     "<dc>1</dc>",
		f2:     "DISP_PARAM_BYTES",
		f3:     "<vdc>2</vdc>",
		fboSrc: "FBO_SERVICE_ELF",
	} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(body), 0o644)
	}
	// Setup G1 donor directory to copy_dir
	donorFod := filepath.Join(donor, "odm", "etc", "fod", "calib.dat")
	_ = os.MkdirAll(filepath.Dir(donorFod), 0o755)
	_ = os.WriteFile(donorFod, []byte("FOD_CALIB_DATA"), 0o644)

	snap := snaps.Begin("b-n1", "c-n1", "dir-ops")
	out, err := ApplyFilePatchesDetailed(donor, target, []FilePatchRule{
		{Op: "delete_dir", TargetRel: "product/etc/displayconfig"},
		{Op: "delete_dir", TargetRel: "product/etc/disp_param"},
		{Op: "delete_dir", TargetRel: "vendor/etc/displayconfig"},
		{Op: "delete_dir", TargetRel: "vendor/etc/disp_param"}, // intentionally absent!
		{Op: "copy_dir", SourcePath: "odm/etc/fod", TargetRel: "odm/etc/fod"},
		{Op: "move", SourcePath: "system/bin/fbo_daemon", TargetRel: "product/bin/fbo_daemon"},
	}, snaps, snap)
	if err != nil {
		t.Fatalf("ApplyFilePatchesDetailed(N1): %v", err)
	}
	if err := snaps.Commit(snap); err != nil {
		t.Fatal(err)
	}
	if len(out.MissedRules) != 1 || !strings.Contains(out.MissedRules[0], "vendor/etc/disp_param") {
		t.Fatalf("expected 1 missed rule for absent vendor/etc/disp_param, got %+v", out.MissedRules)
	}
	if _, err := os.Stat(f1); !os.IsNotExist(err) {
		t.Fatalf("expected %s deleted", f1)
	}
	if _, err := os.Stat(fboSrc); !os.IsNotExist(err) {
		t.Fatalf("expected moved source %s gone", fboSrc)
	}
	movedDst := filepath.Join(target, "product", "bin", "fbo_daemon")
	if got, err := os.ReadFile(movedDst); err != nil || string(got) != "FBO_SERVICE_ELF" {
		t.Fatalf("moved destination mismatch: %q (%v)", string(got), err)
	}
	copiedDst := filepath.Join(target, "odm", "etc", "fod", "calib.dat")
	if got, err := os.ReadFile(copiedDst); err != nil || string(got) != "FOD_CALIB_DATA" {
		t.Fatalf("copy_dir destination mismatch: %q (%v)", string(got), err)
	}

	// Rollback must restore ALL deleted dirs, move back fbo_daemon, and remove newly copied calib.dat byte-for-byte!
	if _, err := snaps.Restore("b-n1", snap.ID, []string{target}); err != nil {
		t.Fatalf("Restore(N1): %v", err)
	}
	for p, want := range map[string]string{
		f1:     "<dc>1</dc>",
		f2:     "DISP_PARAM_BYTES",
		f3:     "<vdc>2</vdc>",
		fboSrc: "FBO_SERVICE_ELF",
	} {
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Fatalf("rollback failed to restore %s: got=%q want=%q err=%v", p, string(got), want, err)
		}
	}
	if _, err := os.Stat(movedDst); !os.IsNotExist(err) {
		t.Fatalf("rollback should remove newly moved destination %s", movedDst)
	}
	if _, err := os.Stat(copiedDst); !os.IsNotExist(err) {
		t.Fatalf("rollback should remove newly copied file %s", copiedDst)
	}
}

func TestN13PropPresetRulesMultiFileEmptyRejectAndRollback(t *testing.T) {
	tmp := t.TempDir()
	wt := filepath.Join(tmp, "work")
	p1 := filepath.Join(wt, "system", "build.prop")
	p2 := filepath.Join(wt, "product", "etc", "build.prop")
	_ = os.MkdirAll(filepath.Dir(p1), 0o755)
	_ = os.MkdirAll(filepath.Dir(p2), 0o755)
	orig1 := "ro.product.mod_device=old_base\nro.other=keep1\n"
	orig2 := "ro.product.mod_device=old_prod\nro.other=keep2\n"
	_ = os.WriteFile(p1, []byte(orig1), 0o644)
	_ = os.WriteFile(p2, []byte(orig2), 0o644)

	snaps, _ := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	// 1. Blank required value must error immediately without touching files.
	if _, err := ApplyPropPresetRules(wt, []PropPresetRule{
		{Key: "ro.product.mod_device", Choice: "custom", CustomValue: "", RequireValue: true, ApplyAllFiles: true},
	}, snaps, snaps.Begin("b", "c", "blank")); err == nil {
		t.Fatal("expected error for blank required custom prop value")
	}

	// 2. Non-empty value updates BOTH definitions AND reports missing key explicitly.
	snap := snaps.Begin("b-prop", "c-prop", "a1")
	out, err := ApplyPropPresetRules(wt, []PropPresetRule{
		{Key: "ro.product.mod_device", Choice: "custom", CustomValue: "venus", RequireValue: true, ApplyAllFiles: true},
		{Key: "ro.nonexistent.key", Choice: "custom", CustomValue: "1", RequireValue: true, ApplyAllFiles: true},
	}, snaps, snap)
	if err != nil {
		t.Fatalf("ApplyPropPresetRules: %v", err)
	}
	if err := snaps.Commit(snap); err != nil {
		t.Fatal(err)
	}
	if len(out.ChangedFiles) != 2 || len(out.MissedRules) != 1 {
		t.Fatalf("expected 2 changed files and 1 missed rule, got %+v", out)
	}
	g1, _ := os.ReadFile(p1)
	g2, _ := os.ReadFile(p2)
	if !strings.Contains(string(g1), "ro.product.mod_device=venus") || !strings.Contains(string(g2), "ro.product.mod_device=venus") {
		t.Fatalf("expected both build.prop updated: p1=%q p2=%q", string(g1), string(g2))
	}

	// 3. Rollback restores both files byte-for-byte.
	if _, err := snaps.Restore("b-prop", snap.ID, []string{wt}); err != nil {
		t.Fatal(err)
	}
	r1, _ := os.ReadFile(p1)
	r2, _ := os.ReadFile(p2)
	if string(r1) != orig1 || string(r2) != orig2 {
		t.Fatalf("prop rollback mismatch: r1=%q r2=%q", string(r1), string(r2))
	}
}

// buildMinimalELF64WithNeeded creates a valid little-endian AArch64 ELF64 binary with DT_NEEDED entries
// so debug/elf.Open + ImportedLibraries parses it cleanly in unit tests without needing external NDK binaries.
func buildMinimalELF64WithNeeded(needed []string) []byte {
	var strtab bytes.Buffer
	strtab.WriteByte(0)
	var nameOffs []uint64
	for _, lib := range needed {
		nameOffs = append(nameOffs, uint64(strtab.Len()))
		strtab.WriteString(lib)
		strtab.WriteByte(0)
	}
	dynStrBytes := strtab.Bytes()

	// Sections: 0=NULL, 1=.shstrtab, 2=.dynstr, 3=.dynamic
	shstrtab := []byte("\x00.shstrtab\x00.dynstr\x00.dynamic\x00")
	// .dynamic entries: each DT_NEEDED + DT_STRTAB + DT_STRSZ + DT_NULL (16 bytes each)
	var dynBuf bytes.Buffer
	writeDyn := func(tag, val uint64) {
		var b [16]byte
		binary.LittleEndian.PutUint64(b[0:8], tag)
		binary.LittleEndian.PutUint64(b[8:16], val)
		dynBuf.Write(b[:])
	}
	for _, off := range nameOffs {
		writeDyn(1, off) // DT_NEEDED
	}
	writeDyn(5, 0) // DT_STRTAB
	writeDyn(10, uint64(len(dynStrBytes)))
	writeDyn(0, 0) // DT_NULL
	dynBytes := dynBuf.Bytes()

	const ehdrSize = 64
	shstrOff := uint64(ehdrSize)
	dynStrOff := (shstrOff + uint64(len(shstrtab)) + 7) &^ 7
	dynOff := (dynStrOff + uint64(len(dynStrBytes)) + 7) &^ 7
	shOff := (dynOff + uint64(len(dynBytes)) + 7) &^ 7

	totalSize := shOff + 4*64
	buf := make([]byte, totalSize)
	// ELF64 header
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4] = 2 // ELFCLASS64
	buf[5] = 1 // ELFDATA2LSB
	buf[6] = 1 // EV_CURRENT
	binary.LittleEndian.PutUint16(buf[16:18], 3)   // ET_DYN
	binary.LittleEndian.PutUint16(buf[18:20], 183) // EM_AARCH64
	binary.LittleEndian.PutUint32(buf[20:24], 1)   // EV_CURRENT
	binary.LittleEndian.PutUint64(buf[40:48], shOff)
	binary.LittleEndian.PutUint16(buf[52:54], ehdrSize)
	binary.LittleEndian.PutUint16(buf[58:60], 64) // shentsize
	binary.LittleEndian.PutUint16(buf[60:62], 4)  // shnum
	binary.LittleEndian.PutUint16(buf[62:64], 1)  // shstrndx

	copy(buf[shstrOff:], shstrtab)
	copy(buf[dynStrOff:], dynStrBytes)
	copy(buf[dynOff:], dynBytes)

	writeShdr := func(idx int, nameOff, shType, off, size uint64, link uint32, entSize uint64) {
		base := shOff + uint64(idx)*64
		binary.LittleEndian.PutUint32(buf[base:base+4], uint32(nameOff))
		binary.LittleEndian.PutUint32(buf[base+4:base+8], uint32(shType))
		binary.LittleEndian.PutUint64(buf[base+24:base+32], off)
		binary.LittleEndian.PutUint64(buf[base+32:base+40], size)
		binary.LittleEndian.PutUint32(buf[base+40:base+44], link)
		binary.LittleEndian.PutUint64(buf[base+56:base+64], entSize)
	}
	writeShdr(1, 1, 3, shstrOff, uint64(len(shstrtab)), 0, 0)         // .shstrtab (SHT_STRTAB)
	writeShdr(2, 11, 3, dynStrOff, uint64(len(dynStrBytes)), 0, 0)    // .dynstr (SHT_STRTAB)
	writeShdr(3, 19, 6, dynOff, uint64(len(dynBytes)), 2, 16)         // .dynamic (SHT_DYNAMIC, link=.dynstr)
	return buf
}

func TestN7DependencyAutofillTransitiveAndUnresolved(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target")
	donor := filepath.Join(tmp, "donor")

	// Target has libfeature.so needing libmid.so and libmissing_everywhere.so.
	// Donor has libmid.so needing libleaf.so, and donor has libleaf.so.
	writeELF := func(root, rel string, needed []string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, buildMinimalELF64WithNeeded(needed), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeELF(target, "odm/lib64/libfeature.so", []string{"libmid.so", "libmissing_everywhere.so", "libc.so"})
	writeELF(donor, "odm/lib64/libmid.so", []string{"libleaf.so"})
	writeELF(donor, "odm/lib64/libleaf.so", nil)

	plan, err := BuildDependencyAutofillPlan(target, donor, []string{"odm/lib64/libfeature.so"})
	if err != nil {
		t.Fatalf("BuildDependencyAutofillPlan: %v", err)
	}
	if plan.MatchedCount != 2 {
		t.Fatalf("expected 2 transitive autofill rules (libmid.so + libleaf.so), got %+v", plan)
	}
	if len(plan.Unresolved) != 1 || !strings.Contains(plan.Unresolved[0], "libmissing_everywhere.so") {
		t.Fatalf("expected explicit unresolved libmissing_everywhere.so, got %+v", plan.Unresolved)
	}
}
