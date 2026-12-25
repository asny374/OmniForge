package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/taskqueue"
)

func TestAVBKeyringRestartAndRemoval(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "程序 数据")
	start := func() *Service {
		s, err := NewService(data)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "私钥 文件.pem")
	original := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	writeP1Fixture(t, path, original)
	info, err := avb.InspectSigningKey(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	svc := start()
	defer func() { svc.Shutdown(ctx) }()
	if svc.SaveAVBKey(path, strings.Repeat("0", 64)).OK || svc.RemoveAVBKey("../config/settings.yaml").OK {
		t.Fatal("invalid fingerprint accepted")
	}
	result := svc.SaveAVBKey(path, info.SHA256)
	if !result.OK {
		t.Fatal(result.Error)
	}
	if pathIdentity(filepath.Dir(result.Data.Path)) != pathIdentity(filepath.Join(data, avbKeyDir)) {
		t.Fatal("key saved outside program data")
	}
	sealed, err := os.ReadFile(result.Data.Path)
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("PRIVATE KEY")) || bytes.Contains(sealed, key.D.Bytes()) {
		t.Fatal("missing or plaintext key file")
	}
	if svc.SaveAVBKey(path, info.SHA256).OK {
		t.Fatal("duplicate import accepted")
	}
	again, err := os.ReadFile(result.Data.Path)
	if err != nil || !bytes.Equal(sealed, again) {
		t.Fatal("duplicate import modified stored key")
	}
	svc.Shutdown(ctx)
	backup := path + ".bak"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	svc = start()
	keys := svc.ListAVBKeys()
	if !keys.OK || len(keys.Data) != 1 || keys.Data[0] != result.Data {
		t.Fatalf("failed to reload key: %+v", keys)
	}
	public, err := json.Marshal(keys.Data)
	if err != nil || bytes.Contains(public, []byte("PRIVATE KEY")) || bytes.Contains(public, []byte(filepath.Base(path))) {
		t.Fatal("key list exposed source material")
	}
	source := filepath.Join(root, "原版 vbmeta.img")
	image := make([]byte, 256)
	copy(image, "AVB0")
	binary.BigEndian.PutUint32(image[4:], 1)
	writeP1Fixture(t, source, image)
	stored := keys.Data[0]
	sign := func() taskqueue.TaskSnapshot {
		return partitionTestTask(t, svc, svc.SignStandaloneVBMeta(source, stored.Path, stored.SHA256, ""))
	}
	task := sign()
	signed, ok := task.ResultData.(avbSignExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || signed.After.SignatureStatus != "valid" || signed.After.PublicKeySHA256 != info.SHA256 {
		t.Fatalf("stored key signing failed: %+v", task.PublicError)
	}
	sealed[len(sealed)/2] ^= 1
	writeP1Fixture(t, stored.Path, sealed)
	if sign().Status != taskqueue.StatusFailed {
		t.Fatal("altered key accepted")
	}
	if !svc.RemoveAVBKey(info.SHA256).OK || len(svc.ListAVBKeys().Data) != 0 {
		t.Fatal("failed to remove unreadable key")
	}
	if sign().Status != taskqueue.StatusFailed {
		t.Fatal("removed key used again")
	}
	if !svc.SaveAVBKey(backup, info.SHA256).OK {
		t.Fatal("failed to reimport")
	}
	extra := filepath.Join(data, avbKeyDir, "我的备份.pem")
	writeP1Fixture(t, extra, original)
	if !svc.FactoryReset(factoryResetConfirmation).OK {
		t.Fatal("factory reset failed")
	}
	if _, err := os.Stat(stored.Path); !os.IsNotExist(err) {
		t.Fatal("reset left encrypted key")
	}
	if raw, err := os.ReadFile(extra); err != nil || !bytes.Equal(raw, original) {
		t.Fatal("reset touched an unrelated PEM")
	}
	savedSource, err := os.ReadFile(backup)
	if err != nil || !bytes.Equal(savedSource, original) {
		t.Fatal("source changed")
	}
}
