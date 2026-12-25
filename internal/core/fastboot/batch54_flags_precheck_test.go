package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

func TestBatch54PrecheckReportsUnchainedAndFlagsRepairAndForceExport(t *testing.T) {
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	altKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx := context.Background()

	altKeyPath := filepath.Join(dir, "用户自备 密钥.pem")
	altPKCS8, err := x509.MarshalPKCS8PrivateKey(altKey)
	if err != nil {
		t.Fatal(err)
	}
	writeBaselineFixture(t, altKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: altPKCS8}))
	altInfo, err := avb.InspectSigningKey(altKeyPath)
	if err != nil {
		t.Fatal(err)
	}

	const bootMember = "rom/images/boot.img"
	const custMember = "rom/images/cust.img"
	const vbmetaMember = "rom/images/vbmeta.img"

	origBoot := []byte("original boot image")
	origCust := []byte("original cust image")
	vbmetaBytes, rootPub := signedBaselineVBMeta(t, rootKey, origBoot, true)

	// Pack archive containing vbmeta + boot (in-chain) + cust (unchained).
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{
		"rom/flash_all.sh": []byte("#!/bin/sh\n"),
		bootMember:         origBoot,
		custMember:         origCust,
		vbmetaMember:       vbmetaBytes,
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(dir, "测试 线刷包.tgz")
	writeBaselineFixture(t, archivePath, buf.Bytes())
	anchorPath := filepath.Join(dir, "原厂公钥.avbpubkey")
	writeBaselineFixture(t, anchorPath, rootPub)
	anchor, err := avb.ReadTrustAnchor(anchorPath)
	if err != nil {
		t.Fatal(err)
	}

	preview, err := Inspect(ctx, archivePath, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Modifying ONLY unchained cust.img must NOT block P1 and must report cust.img in UnchainedMembers.
	newCustPath := filepath.Join(dir, "修改 cust.img")
	writeBaselineFixture(t, newCustPath, []byte("modified cust image"))
	custOnly, err := PrecheckReplacements(ctx, preview, []Replacement{{Member: custMember, Source: newCustPath}}, anchor, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if custOnly.Blocked || len(custOnly.FlagsRepairs) != 0 || !slices.Equal(custOnly.UnchainedMembers, []string{custMember}) {
		t.Fatalf("unexpected unchained precheck result: %+v", custOnly)
	}

	// 2. Modifying boot.img (in-chain) + cust.img (unchained) blocks P1 and produces BOTH HashRepairs and FlagsRepairs.
	newBootPath := filepath.Join(dir, "修改 boot.img")
	writeBaselineFixture(t, newBootPath, []byte("modified boot image"))
	changes := []Replacement{
		{Member: bootMember, Source: newBootPath},
		{Member: custMember, Source: newCustPath},
	}
	checked, err := PrecheckReplacements(ctx, preview, changes, anchor, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !checked.Blocked || len(checked.HashRepairs) != 1 || len(checked.FlagsRepairs) != 1 {
		t.Fatalf("expected P1 block with hash & flags repair options: %+v", checked)
	}
	if !slices.Equal(checked.UnchainedMembers, []string{custMember}) {
		t.Fatalf("expected cust in UnchainedMembers: %+v", checked.UnchainedMembers)
	}
	plan := checked.FlagsRepairs[0]
	if plan.VBMeta != vbmetaMember || plan.CurrentFlags != avb.FlagNone ||
		plan.RecommendedFlags != avb.FlagVerificationDisabled || !slices.Equal(plan.AffectedMembers, []string{bootMember}) {
		t.Fatalf("unexpected FlagsRepair plan: %+v", plan)
	}

	// 3. SignFlagsRepair rejects invalid flags (0 or 4), and generates a valid --flags 2 vbmeta using user's alt key.
	if _, err := SignFlagsRepair(ctx, preview, plan, avb.FlagNone, altKeyPath, altInfo.SHA256, filepath.Join(dir, "bad0.img"), nil); err == nil {
		t.Fatal("SignFlagsRepair accepted flags=0")
	}
	if _, err := SignFlagsRepair(ctx, preview, plan, 4, altKeyPath, altInfo.SHA256, filepath.Join(dir, "bad4.img"), nil); err == nil {
		t.Fatal("SignFlagsRepair accepted flags=4")
	}

	flagsOut := filepath.Join(dir, "flags2 vbmeta.img")
	signed, err := SignFlagsRepair(ctx, preview, plan, avb.FlagVerificationDisabled, altKeyPath, altInfo.SHA256, flagsOut, nil)
	if err != nil {
		t.Fatalf("SignFlagsRepair failed: %v", err)
	}
	if signed.After.Flags != avb.FlagVerificationDisabled || signed.After.SignatureStatus != "valid" ||
		signed.FlagsUpdate == nil || !signed.FlagsUpdate.VerificationDisabled || signed.FlagsUpdate.HashtreeDisabled || !signed.FlagsUpdate.FstabUntouched {
		t.Fatalf("unexpected SignFlagsRepair result: %+v", signed)
	}

	// 4. Applying the --flags 2 vbmeta keeps AuditTrust honest (still blocks normal Repack with trust anchor).
	withFlags := append(slices.Clone(changes), Replacement{Member: vbmetaMember, Source: flagsOut})
	normalOut := filepath.Join(dir, "normal-blocked.tgz")
	_, err = Repack(ctx, preview, withFlags, normalOut, 1, &anchor, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodePrecheckBlocked || apperr.AsError(err).RuleID != "P1" {
		t.Fatalf("normal Repack should still block P1 on --flags/key-change vbmeta, got: %v", err)
	}

	// 5. RepackWithOptions(ForceP1: true) succeeds and audits skipped P1 checks cleanly.
	forcedOut := filepath.Join(dir, "forced-flags.tgz")
	res, err := RepackWithOptions(ctx, preview, withFlags, forcedOut, 1, &anchor, RepackOptions{
		Rules:   FilesystemRules{P2: true, P3: true, P4: true},
		ForceP1: true,
	}, nil)
	if err != nil {
		t.Fatalf("forced P1 Repack failed: %v", err)
	}
	if !res.AVB.ForcedP1Export || len(res.AVB.SkippedP1Checks) == 0 {
		t.Fatalf("expected ForcedP1Export and SkippedP1Checks: %+v", res.AVB)
	}
	// Verify trust reason mentions flags when signed with matching root key as well.
	rootKeyPath := filepath.Join(dir, "root.pem")
	rootPKCS8, err := x509.MarshalPKCS8PrivateKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	writeBaselineFixture(t, rootKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rootPKCS8}))
	rootInfo, err := avb.InspectSigningKey(rootKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	sameKeyFlagsOut := filepath.Join(dir, "same-key-flags2.img")
	if _, err := SignFlagsRepair(ctx, preview, plan, avb.FlagVerificationDisabled, rootKeyPath, rootInfo.SHA256, sameKeyFlagsOut, nil); err != nil {
		t.Fatalf("same-key SignFlagsRepair failed: %v", err)
	}
	recheckSameKey, err := PrecheckReplacements(ctx, preview, []Replacement{
		{Member: bootMember, Source: newBootPath},
		{Member: vbmetaMember, Source: sameKeyFlagsOut},
	}, anchor, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !recheckSameKey.Blocked {
		t.Fatal("same-key flags=2 vbmeta must not silently claim verified")
	}
	// Check AuditTrust reason describes flags=2 accurately.
	sameKeyBytes, err := os.ReadFile(sameKeyFlagsOut)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := avb.ReadVBMeta(bytes.NewReader(sameKeyBytes))
	if err != nil {
		t.Fatal(err)
	}
	trust := AuditTrust(AVBOverview{VBMeta: []VBMetaEntry{{Member: vbmetaMember, Kind: "vbmeta", Metadata: &meta}}}, anchor)
	if len(trust.Entries) != 1 || trust.Entries[0].Status != "unchecked" || !strings.Contains(trust.Entries[0].Reason, "禁用 verification") {
		t.Fatalf("unexpected flags trust audit entry: %+v", trust.Entries)
	}
}

func TestBatch54FlagsRepairsTargetsTopLevelRootOnlyAndRecommendsExactBits(t *testing.T) {
	const root = "rom/images/vbmeta.img"
	const child = "rom/images/vbmeta_system.img"
	const sysImg = "rom/images/system.img"
	const bootImg = "rom/images/boot.img"

	ov := AVBOverview{
		VBMeta: []VBMetaEntry{
			{Member: root, Kind: "vbmeta", Metadata: &avb.Metadata{SignatureStatus: "valid", PublicKeySHA256: "rootkey"}},
			{Member: child, Kind: "vbmeta", Metadata: &avb.Metadata{SignatureStatus: "valid", PublicKeySHA256: "childkey"}},
		},
		References: []AVBReference{
			{Member: child, VBMetaMember: root, Kind: "chain"},
			{Member: sysImg, VBMetaMember: child, Kind: "hashtree"},
			{Member: bootImg, VBMetaMember: root, Kind: "hash"},
		},
	}
	trust := TrustAudit{
		AnchorSHA256: "rootkey",
		Entries: []TrustCheck{
			{Member: root, Status: "verified"},
			{Member: child, Parent: root, Status: "verified"},
		},
	}
	images := []Image{{Member: root}, {Member: child}, {Member: sysImg}, {Member: bootImg}}

	// 1. Hashtree-only regression under chained child vbmeta_system -> recommends flags=1 on top-level vbmeta only.
	treeOnly := flagsRepairs(ov, ov, trust, images, []BaselineCheck{
		{Kind: "hashtree", Member: sysImg, VBMeta: child, Before: "match", After: "mismatch", Result: "regression"},
	}, nil, map[string]preparedReplacement{})
	if len(treeOnly) != 1 || treeOnly[0].VBMeta != root || treeOnly[0].RecommendedFlags != avb.FlagHashtreeDisabled ||
		!slices.Equal(treeOnly[0].AffectedMembers, []string{sysImg}) {
		t.Fatalf("unexpected hashtree-only flags repair: %+v", treeOnly)
	}

	// 2. Both hashtree and hash regressions -> recommends flags=3 (both bits) on top-level vbmeta only.
	both := flagsRepairs(ov, ov, trust, images, []BaselineCheck{
		{Kind: "hashtree", Member: sysImg, VBMeta: child, Before: "match", After: "mismatch", Result: "regression"},
		{Kind: "hash", Member: bootImg, VBMeta: root, Before: "match", After: "mismatch", Result: "regression"},
	}, nil, map[string]preparedReplacement{})
	if len(both) != 1 || both[0].VBMeta != root || both[0].RecommendedFlags != avb.FlagDisableAll ||
		!slices.Equal(both[0].AffectedMembers, []string{bootImg, sysImg}) {
		t.Fatalf("unexpected mixed flags repair: %+v", both)
	}
}
