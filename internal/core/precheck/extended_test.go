package precheck

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func writeSyntheticVBMeta(t *testing.T, dest string, rollback uint64, location uint32) {
	t.Helper()
	var hdr [256]byte
	copy(hdr[0:4], "AVB0")
	binary.BigEndian.PutUint32(hdr[4:8], 1)     // major = 1
	binary.BigEndian.PutUint32(hdr[8:12], 0)    // minor = 0
	binary.BigEndian.PutUint64(hdr[12:20], 0)   // auth size = 0
	binary.BigEndian.PutUint64(hdr[20:28], 0)   // aux size = 0
	binary.BigEndian.PutUint32(hdr[28:32], 0)   // alg = NONE
	binary.BigEndian.PutUint64(hdr[112:120], rollback)
	binary.BigEndian.PutUint32(hdr[120:124], 0) // flags = 0
	binary.BigEndian.PutUint32(hdr[124:128], location)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, hdr[:], 0644); err != nil {
		t.Fatal(err)
	}
}

func makeSelfSignedCertDER(t *testing.T, subject pkix.Name, email string) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if email != "" {
		subject.ExtraNames = append(subject.ExtraNames, pkix.AttributeTypeAndValue{
			Type:  asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 1}, // emailAddress
			Value: email,
		})
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      subject,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func wrapCertInPKCS7(t *testing.T, certDER []byte) []byte {
	t.Helper()
	type signedData struct {
		Version          int
		DigestAlgorithms asn1.RawValue
		EncapContentInfo asn1.RawValue
		Certificates     asn1.RawValue `asn1:"tag:0"`
	}
	type contentInfo struct {
		ContentType asn1.ObjectIdentifier
		Content     asn1.RawValue `asn1:"explicit,tag:0"`
	}
	emptySet, _ := asn1.Marshal(struct{}{})
	emptySet[0] = 0x31 // SET
	emptySeq, _ := asn1.Marshal(struct{}{})
	sdBytes, err := asn1.Marshal(signedData{
		Version:          1,
		DigestAlgorithms: asn1.RawValue{FullBytes: emptySet},
		EncapContentInfo: asn1.RawValue{FullBytes: emptySeq},
		Certificates:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: certDER},
	})
	if err != nil {
		t.Fatal(err)
	}
	ciBytes, err := asn1.Marshal(contentInfo{
		ContentType: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}, // signedData
		Content:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: sdBytes},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ciBytes
}

func createSyntheticZip(t *testing.T, dest string, files map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestP5EROFSCompatibility(t *testing.T) {
	root := filepath.Join(t.TempDir(), "预检 P5 测试")

	// 1. Raw boot image with kernel 5.10.168 -> big pcluster (65536) must trigger P5 warning.
	rawBoot := filepath.Join(root, "boot_510.img")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	rawPayload := append([]byte("ANDROID!\x00\x00\x00\x00"), []byte("Linux version 5.10.168-android12-9-00012 (build-user@build-host)\x00")...)
	if err := os.WriteFile(rawBoot, rawPayload, 0644); err != nil {
		t.Fatal(err)
	}

	rule, details, err := CheckP5EROFSCompatibility(context.Background(), P5Request{
		Partition:     "product",
		Filesystem:    "erofs",
		Compressor:    "lz4hc,9",
		PClusterBytes: 65536,
		BootImagePath: rawBoot,
	})
	if err != nil {
		t.Fatalf("CheckP5 raw boot failed: %v", err)
	}
	if !details.Kernel.Found || details.Kernel.VersionString != "5.10.168" || details.Kernel.Source != "image_raw" {
		t.Fatalf("unexpected kernel info: %+v", details.Kernel)
	}
	if rule.Status != RuleStatusWarning || rule.WarningCount != 1 || rule.Findings[0].Code != CodeP5BigPClusterKernelOld {
		t.Fatalf("expected P5 big pcluster warning on 5.10, got %+v", rule)
	}

	// 2. Gzipped kernel payload inside boot image with kernel 5.15.104 -> big pcluster + lz4hc passes; lzma warns (>= 5.16).
	// Include repeated prefix words so deflate compresses the banner text via LZ77 rather than storing literal ASCII.
	var gzBuf bytes.Buffer
	gzBuf.WriteString("ANDROID!header-padding")
	gzw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = gzw.Write([]byte("Linux version prefix-padding-1234567890-Linux version 5.15.104-android13-8-g123456\x00"))
	_ = gzw.Close()
	if bytes.Contains(gzBuf.Bytes(), []byte("Linux version 5.15.104")) {
		t.Fatalf("test fixture did not compress banner as expected")
	}
	gzBoot := filepath.Join(root, "boot_515_gz.img")
	if err := os.WriteFile(gzBoot, gzBuf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	passRule, passDetails, err := CheckP5EROFSCompatibility(context.Background(), P5Request{
		Partition:     "mi_ext",
		Filesystem:    "erofs",
		Compressor:    "lz4hc,9",
		PClusterBytes: 65536,
		BootImagePath: gzBoot,
	})
	if err != nil {
		t.Fatalf("CheckP5 gz boot failed: %v", err)
	}
	if passDetails.Kernel.VersionString != "5.15.104" || passDetails.Kernel.Source != "image_gzip" {
		t.Fatalf("expected image_gzip 5.15.104, got %+v", passDetails.Kernel)
	}
	if passRule.Status != RuleStatusPassed {
		t.Fatalf("expected pass on 5.15.104 + lz4hc + 65536, got %+v", passRule)
	}

	lzmaRule, _, err := CheckP5EROFSCompatibility(context.Background(), P5Request{
		Filesystem:    "erofs",
		Compressor:    "lzma,6",
		PClusterBytes: 4096,
		BootImagePath: gzBoot,
	})
	if err != nil || lzmaRule.Status != RuleStatusWarning || lzmaRule.Findings[0].Code != CodeP5CompressorKernelOld {
		t.Fatalf("expected P5 lzma warning on 5.15.104, got %+v err=%v", lzmaRule, err)
	}

	// 3. No kernel banner -> honest "未读到" and uncomparable warning for big pcluster.
	emptyBoot := filepath.Join(root, "empty.img")
	if err := os.WriteFile(emptyBoot, []byte("random-non-kernel-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	unkRule, unkDetails, err := CheckP5EROFSCompatibility(context.Background(), P5Request{
		Filesystem:    "erofs",
		Compressor:    "lz4",
		PClusterBytes: 65536,
		BootImagePath: emptyBoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	if unkDetails.Kernel.Found || unkDetails.Kernel.VersionString != "未读到" {
		t.Fatalf("expected honest 未读到, got %+v", unkDetails.Kernel)
	}
	if unkRule.Status != RuleStatusWarning || unkRule.UncomparableCount != 1 {
		t.Fatalf("expected uncomparable warning when kernel unknown, got %+v", unkRule)
	}
}

func TestP6ARBRollback(t *testing.T) {
	root := filepath.Join(t.TempDir(), "预检 P6 测试")
	baseImg := filepath.Join(root, "base_vbmeta.img")
	lowImg := filepath.Join(root, "low_vbmeta.img")
	sameImg := filepath.Join(root, "same_vbmeta.img")
	highImg := filepath.Join(root, "high_vbmeta.img")

	writeSyntheticVBMeta(t, baseImg, 10, 0)
	writeSyntheticVBMeta(t, lowImg, 9, 0)
	writeSyntheticVBMeta(t, sameImg, 10, 0)
	writeSyntheticVBMeta(t, highImg, 11, 0)

	// 1. Downgrade below baseline -> blocked (OF-4001/P6) + device explicitly unchecked.
	rep, err := EvaluateExtended(context.Background(), ExtendedRequest{
		EnableP6: true,
		P6: &P6Request{
			BaselineImagePath:  baseImg,
			CandidateImagePath: lowImg,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed || rep.BlockingCount != 1 {
		t.Fatalf("expected P6 downgrade block, got %+v", rep)
	}
	if rep.P6 == nil || rep.P6.DeviceRollback != "未检" || rep.P6.DeviceStatus != "unchecked" {
		t.Fatalf("expected explicit unchecked device rollback, got %+v", rep.P6)
	}
	blockErr := rep.BlockingError()
	if blockErr == nil || apperr.ToPublic(blockErr).Code != apperr.CodePrecheckBlocked || apperr.ToPublic(blockErr).RuleID != RuleP6 {
		t.Fatalf("expected OF-4001/P6 error, got %v", blockErr)
	}

	// 2. Equal to baseline, device unavailable -> no blocking, but explicit device unchecked warning.
	sameRule, sameDetails, err := CheckP6ARBRollback(context.Background(), P6Request{
		BaselineImagePath:  baseImg,
		CandidateImagePath: sameImg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sameRule.BlockingCount != 0 || sameRule.UncomparableCount != 1 || sameDetails.DeviceStatus != "unchecked" {
		t.Fatalf("expected 0 blocking + 1 device unchecked warning, got rule=%+v details=%+v", sameRule, sameDetails)
	}

	// 3. Higher than baseline but below known device rollback (12) -> blocked!
	devARB := uint64(12)
	devRule, devDetails, err := CheckP6ARBRollback(context.Background(), P6Request{
		BaselineImagePath:  baseImg,
		CandidateImagePath: highImg,
		DeviceRollback:     &devARB,
	})
	if err != nil {
		t.Fatal(err)
	}
	if devRule.BlockingCount != 1 || devDetails.DeviceStatus != "blocked" {
		t.Fatalf("expected device downgrade block, got rule=%+v details=%+v", devRule, devDetails)
	}
}

func TestP7SamsungBinaryAndKnox(t *testing.T) {
	info9, ok := ParseSamsungBinaryVersion("AP_G998BXXS9EWH1_CL26625352.tar.md5")
	if !ok || info9.BinaryChar != "9" || info9.BinaryLevel != 9 {
		t.Fatalf("failed to parse binary 9: %+v ok=%v", info9, ok)
	}
	infoA, ok := ParseSamsungBinaryVersion("S918BXXUAEXH7")
	if !ok || infoA.BinaryChar != "A" || infoA.BinaryLevel != 10 {
		t.Fatalf("failed to parse binary A (10): %+v ok=%v", infoA, ok)
	}

	// 1. Binary downgrade + missing Knox confirmation -> 2 blocking findings.
	rep, err := EvaluateExtended(context.Background(), ExtendedRequest{
		EnableP7: true,
		P7: &P7Request{
			Active:           true,
			BaselineVersion:  "AP_G998BXXS9EWH1.tar.md5",
			CandidateVersion: "AP_G998BXXU8EWA1.tar.md5",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed || rep.BlockingCount != 2 {
		t.Fatalf("expected 2 P7 blocks (binary downgrade + knox), got %+v", rep)
	}
	if pub := apperr.ToPublic(rep.BlockingError()); pub.Code != apperr.CodePrecheckBlocked || pub.RuleID != RuleP7 {
		t.Fatalf("expected OF-4001/P7, got %+v", pub)
	}

	// 2. Equal binary, missing Knox confirmation -> still blocked!
	noKnoxRule, noKnoxDetails := CheckP7Samsung(P7Request{
		Active:           true,
		BaselineVersion:  "G998BXXS9EWH1",
		CandidateVersion: "G998BXXU9EWJ2",
		KnoxConfirmation: "我同意", // wrong phrase
	})
	if noKnoxRule.BlockingCount != 1 || noKnoxDetails.KnoxConfirmed {
		t.Fatalf("expected Knox confirmation block, got rule=%+v details=%+v", noKnoxRule, noKnoxDetails)
	}

	// 3. Equal binary + exact Knox confirmation -> passes cleanly!
	okRule, okDetails := CheckP7Samsung(P7Request{
		Active:           true,
		BaselineVersion:  "G998BXXS9EWH1",
		CandidateVersion: "G998BXXU9EWJ2",
		KnoxConfirmation: SamsungKnoxConfirmPhrase,
	})
	if okRule.Status != RuleStatusPassed || !okDetails.KnoxConfirmed {
		t.Fatalf("expected P7 pass with exact Knox confirmation, got rule=%+v details=%+v", okRule, okDetails)
	}
}

func TestP8OTASignature(t *testing.T) {
	root := filepath.Join(t.TempDir(), "预检 P8 测试")

	testkeyDER := makeSelfSignedCertDER(t, pkix.Name{
		Country:            []string{"US"},
		Organization:       []string{"Android"},
		OrganizationalUnit: []string{"Android"},
		CommonName:         "Android",
	}, "android@android.com")
	testkeyPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: testkeyDER})

	customDER := makeSelfSignedCertDER(t, pkix.Name{
		Organization: []string{"CustomROM"},
		CommonName:   "ReleaseKey",
	}, "release@example.com")
	customPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: customDER})

	// 1. OTA ZIP with testkey in META-INF/com/android/otacert -> warns "官方 Recovery 不认".
	otaTestkeyZip := filepath.Join(root, "ota_testkey.zip")
	createSyntheticZip(t, otaTestkeyZip, map[string][]byte{
		"META-INF/com/google/android/updater-script": []byte("ui_print(\"hi\");\n"),
		"META-INF/com/android/otacert":               testkeyPEM,
	})
	r1, d1, err := CheckP8OTASignature(context.Background(), P8Request{ZipPath: otaTestkeyZip})
	if err != nil {
		t.Fatal(err)
	}
	if !d1.IsOTAZip || !d1.TestKeyDetected || r1.Status != RuleStatusWarning || r1.Findings[0].Code != CodeP8OTATestKey || !strings.Contains(r1.Findings[0].Message, "官方 Recovery 不认") {
		t.Fatalf("expected P8 testkey warning, got rule=%+v details=%+v", r1, d1)
	}

	// 2. OTA ZIP with testkey ONLY inside PKCS#7 META-INF/CERT.RSA -> also detects testkey!
	otaPKCS7Zip := filepath.Join(root, "ota_pkcs7_testkey.zip")
	createSyntheticZip(t, otaPKCS7Zip, map[string][]byte{
		"payload.bin":       []byte("CrAU"),
		"META-INF/CERT.RSA": wrapCertInPKCS7(t, testkeyDER),
	})
	r2, d2, err := CheckP8OTASignature(context.Background(), P8Request{ZipPath: otaPKCS7Zip})
	if err != nil {
		t.Fatal(err)
	}
	if !d2.TestKeyDetected || r2.Status != RuleStatusWarning {
		t.Fatalf("expected P8 PKCS#7 testkey detection, got rule=%+v details=%+v", r2, d2)
	}

	// 3. OTA ZIP signed with custom non-testkey cert -> passes with cert metadata populated.
	otaCustomZip := filepath.Join(root, "ota_custom.zip")
	createSyntheticZip(t, otaCustomZip, map[string][]byte{
		"META-INF/com/google/android/updater-script": []byte("ui_print(\"custom\");\n"),
		"META-INF/com/android/otacert":               customPEM,
	})
	r3, d3, err := CheckP8OTASignature(context.Background(), P8Request{ZipPath: otaCustomZip})
	if err != nil {
		t.Fatal(err)
	}
	if d3.TestKeyDetected || r3.Status != RuleStatusPassed || len(d3.Certificates) != 1 || d3.Certificates[0].SHA256 == "" {
		t.Fatalf("expected P8 pass for custom cert, got rule=%+v details=%+v", r3, d3)
	}

	// 4. Unsigned OTA ZIP -> warning.
	otaUnsignedZip := filepath.Join(root, "ota_unsigned.zip")
	createSyntheticZip(t, otaUnsignedZip, map[string][]byte{
		"META-INF/com/google/android/updater-script": []byte("ui_print(\"unsigned\");\n"),
	})
	r4, _, err := CheckP8OTASignature(context.Background(), P8Request{ZipPath: otaUnsignedZip})
	if err != nil || r4.Status != RuleStatusWarning || r4.Findings[0].Code != CodeP8OTAUnsigned {
		t.Fatalf("expected unsigned OTA warning, got rule=%+v err=%v", r4, err)
	}

	// 5. Non-OTA regular ZIP -> passes cleanly.
	normalZip := filepath.Join(root, "regular.zip")
	createSyntheticZip(t, normalZip, map[string][]byte{"readme.txt": []byte("hello")})
	r5, d5, err := CheckP8OTASignature(context.Background(), P8Request{ZipPath: normalZip})
	if err != nil || d5.IsOTAZip || r5.Status != RuleStatusPassed {
		t.Fatalf("expected non-OTA zip pass, got rule=%+v details=%+v err=%v", r5, d5, err)
	}
}

func TestEvaluateExtendedDisabledRules(t *testing.T) {
	rep, err := EvaluateExtended(context.Background(), ExtendedRequest{
		EnableP5: false,
		EnableP6: false,
		EnableP7: false,
		EnableP8: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || len(rep.Rules) != 4 {
		t.Fatalf("unexpected disabled report: %+v", rep)
	}
	for _, r := range rep.Rules {
		if r.Status != RuleStatusDisabled || r.Enabled {
			t.Fatalf("expected rule %s disabled, got %+v", r.RuleID, r)
		}
	}
}
