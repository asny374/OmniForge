package app

import (
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/taskqueue"
)

const avbKeyDir = "avb-keys"

var avbFingerprint = regexp.MustCompile("^[0-9a-f]{64}$")
var tempKeyName = regexp.MustCompile(`^\.import-[A-Z2-7]{26}$`)

type storedAVBKey struct {
	Path         string `json:"path"`
	SHA256       string `json:"sha256"`
	KnownTestKey bool   `json:"knownTestKey"`
}

func (s *Service) keyring() (*os.Root, error) {
	root, err := os.OpenRoot(s.dataRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir(avbKeyDir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := root.Lstat(avbKeyDir)
	if err != nil || !info.IsDir() {
		return nil, apperr.New(apperr.CodeInvalidPath, "本地密钥库必须是程序数据目录中的普通目录。", avbKeyDir)
	}
	return root.OpenRoot(avbKeyDir)
}

func (s *Service) storedKey(sha string) storedAVBKey {
	return storedAVBKey{Path: filepath.Join(s.dataRoot, avbKeyDir, sha+".ofkey"), SHA256: sha, KnownTestKey: avb.KnownAOSPTestKey(sha)}
}

// Leave unrelated files (including any original PEMs) in the directory.
func clearStoredAVBKeys(data *os.Root) error {
	info, err := data.Lstat(avbKeyDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return apperr.New(apperr.CodeInvalidPath, "无法确认本地密钥库目录。", avbKeyDir)
	}
	root, err := data.OpenRoot(avbKeyDir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		sha, ok := strings.CutSuffix(entry.Name(), ".ofkey")
		if entry.Type().IsRegular() && ((ok && avbFingerprint.MatchString(sha)) || tempKeyName.MatchString(entry.Name())) {
			if err := root.Remove(entry.Name()); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// Only read the filenames on startup. Decryption and fingerprint validation
// happen when a key is used, so an unreadable copy can still be removed.
func (s *Service) ListAVBKeys() Response[[]storedAVBKey] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	root, err := s.keyring()
	if err != nil {
		return errResp[[]storedAVBKey](s.logger, "avb", err)
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return errResp[[]storedAVBKey](s.logger, "avb", err)
	}
	keys := []storedAVBKey{}
	for _, entry := range entries {
		sha, ok := strings.CutSuffix(entry.Name(), ".ofkey")
		if ok && entry.Type().IsRegular() && avbFingerprint.MatchString(sha) {
			keys = append(keys, s.storedKey(sha))
		}
	}
	return okResp(keys)
}

func (s *Service) SaveAVBKey(path, sha string) Response[storedAVBKey] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	sealed, err := avb.ProtectSigningKey(path, sha)
	if err != nil {
		return errResp[storedAVBKey](s.logger, "avb", err)
	}
	root, err := s.keyring()
	if err != nil {
		return errResp[storedAVBKey](s.logger, "avb", err)
	}
	defer root.Close()
	name := sha + ".ofkey"
	if _, err := root.Lstat(name); err == nil {
		return errResp[storedAVBKey](s.logger, "avb", apperr.New(apperr.CodeStateSaveFailed, "该指纹已在本地密钥库中。若需重新导入，请先移除旧副本。", sha))
	} else if !os.IsNotExist(err) {
		return errResp[storedAVBKey](s.logger, "avb", err)
	}
	if err := writeProtectedKey(root, name, sealed); err != nil {
		return errResp[storedAVBKey](s.logger, "avb", apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存加密密钥，请检查程序数据目录。", sha, err))
	}
	s.logger.Info("avb", "已保存加密密钥副本", "keySha256="+sha)
	return okResp(s.storedKey(sha))
}

func writeProtectedKey(root *os.Root, name string, sealed []byte) error {
	tmp := ".import-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(sealed)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, name)
}

func (s *Service) RemoveAVBKey(sha string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if !avbFingerprint.MatchString(sha) {
		return errResp[bool](s.logger, "avb", apperr.New(apperr.CodeKeyInvalid, "无效的 AVB 公钥指纹。", ""))
	}
	for _, task := range s.queue.List() {
		if task.Status != taskqueue.StatusRunning && task.Status != taskqueue.StatusQueued {
			continue
		}
		switch task.Kind {
		case "avb_sign", "fastboot_avb_sign", "avb_batch_sign", "scheme_run", "scheme_batch", "porting_run":
			return errResp[bool](s.logger, "avb", apperr.New(apperr.CodeStateSaveFailed, "请等待签名/管线任务结束后再移除密钥。", task.ID))
		}
	}
	root, err := s.keyring()
	if err != nil {
		return errResp[bool](s.logger, "avb", err)
	}
	defer root.Close()
	name := sha + ".ofkey"
	info, err := root.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("unexpected key file type %s", info.Mode())
	}
	if err == nil {
		err = root.Remove(name)
	}
	if os.IsNotExist(err) {
		return errResp[bool](s.logger, "avb", apperr.New(apperr.CodeFileNotFound, "本地密钥库中不存在该指纹对应的密钥副本。", sha))
	}
	if err != nil {
		return errResp[bool](s.logger, "avb", apperr.Wrap(apperr.CodeStateSaveFailed, "无法移除本地密钥副本。", sha, err))
	}
	s.logger.Info("avb", "已移除本地密钥副本", "keySha256="+sha)
	return okResp(true)
}
