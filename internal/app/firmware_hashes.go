package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"omniforge/internal/core/apperr"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const hashFile = "firmware-hashes.json"
const maxHashBytes = 2 << 20

type FirmwareHash struct {
	Name    string `json:"name"`
	SHA     string `json:"sha256"`
	Source  string `json:"source"`
	Model   string `json:"model,omitempty"`
	Version string `json:"version,omitempty"`
}

func decodeHashes(data []byte) ([]FirmwareHash, error) {
	if len(data) > maxHashBytes || !utf8.Valid(data) {
		return nil, errors.New("invalid size or encoding")
	}
	var rows []FirmwareHash
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{239, 187, 191})))
	d.DisallowUnknownFields()
	if d.Decode(&rows) != nil || d.Decode(new(any)) != io.EOF || rows == nil || len(rows) > 2000 {
		return nil, errors.New("expected array")
	}
	seen := map[string]bool{}
	for i := range rows {
		r := &rows[i]
		r.Name = strings.TrimSpace(r.Name)
		r.Source = strings.TrimSpace(r.Source)
		r.SHA = strings.ToLower(strings.TrimSpace(r.SHA))
		key := strings.ToLower(r.Name)
		if seen[key] || !isFastbootProjectDigest(r.SHA) || r.Source == "" || r.Name == "" || strings.ContainsAny(r.Name, "/\\:") || !filepath.IsLocal(r.Name) || len(r.Name) > 512 || len(r.Source) > 1024 || len(r.Model) > 128 || len(r.Version) > 128 || strings.ContainsAny(r.Name+r.Source+r.Model+r.Version, "\x00\r\n") {
			return nil, fmt.Errorf("invalid entry %d", i+1)
		}
		seen[key] = true
	}
	return rows, nil
}

func (s *Service) readHashes() ([]FirmwareHash, error) {
	root, err := os.OpenRoot(filepath.Join(s.dataRoot, "config"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(hashFile)
	if os.IsNotExist(err) {
		return []FirmwareHash{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxHashBytes {
		return nil, errors.New("invalid hash catalog")
	}
	f, err := root.Open(hashFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxHashBytes+1))
	if err != nil {
		return nil, err
	}
	return decodeHashes(data)
}

func (s *Service) checkFirmwareHash(path, sha string) error {
	s.hashMu.Lock()
	defer s.hashMu.Unlock()
	rows, err := s.readHashes()
	if err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "无法读取固件哈希库，请检查配置目录中的 firmware-hashes.json。", hashFile, err)
	}
	for _, r := range rows {
		if strings.ToLower(r.Name) == strings.ToLower(filepath.Base(path)) && r.SHA != strings.ToLower(sha) {
			return apperr.New(apperr.CodeCorruptedInput, "同名固件的 SHA-256 与本地登记冲突，已停止导入。请核对包和登记来源。", r.Name)
		}
	}
	return nil
}

func saveHashes(dir string, data []byte, export bool) (string, error) {
	f, err := os.CreateTemp(dir, "firmware-hashes-*.json")
	if err != nil {
		return "", err
	}
	path := f.Name()
	done := false
	defer func() {
		if !done {
			os.Remove(path)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if !export {
		if err = os.Rename(path, filepath.Join(dir, hashFile)); err != nil {
			return "", err
		}
	}
	done = true
	return path, nil
}

func (s *Service) FirmwareHashes(action, payload string) Response[[]FirmwareHash] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.hashMu.Lock()
	defer s.hashMu.Unlock()
	fail := func(msg string, err error) Response[[]FirmwareHash] {
		return errResp[[]FirmwareHash](s.logger, "hashes", apperr.Wrap(apperr.CodeCorruptedInput, msg, hashFile, err))
	}
	rows, err := s.readHashes()
	if err != nil {
		return fail("固件哈希库无法读取，请检查 config/firmware-hashes.json。", err)
	}
	switch action {
	case "list":
		return okResp(rows)
	case "merge":
		batch, err := decodeHashes([]byte(payload))
		if err != nil || len(batch) == 0 {
			return fail("请提供非空 JSON 数组，每项包含唯一文件名、64 位十六进制 SHA-256 和来源。", err)
		}
		known := map[string]FirmwareHash{}
		for _, r := range rows {
			known[strings.ToLower(r.Name)] = r
		}
		for _, r := range batch {
			if old, ok := known[strings.ToLower(r.Name)]; ok {
				if old != r {
					return fail("同名记录冲突，未写入任何条目。请先核对 "+r.Name, errors.New("conflict"))
				}
				continue
			}
			rows = append(rows, r)
		}
	case "delete":
		found := false
		for i, r := range rows {
			if r.Name == payload {
				rows = append(rows[:i], rows[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return fail("未找到登记记录，请刷新。", errors.New("missing"))
		}
	default:
		return fail("不支持的哈希库操作。", errors.New("operation"))
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil || len(data) > maxHashBytes || len(rows) > 2000 {
		return fail("哈希库最多 2000 条且不超过 2 MiB。", err)
	}
	if _, err = saveHashes(filepath.Join(s.dataRoot, "config"), data, false); err != nil {
		return errResp[[]FirmwareHash](s.logger, "hashes", apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存哈希库。", hashFile, err))
	}
	return okResp(rows)
}

func (s *Service) ExportFirmwareHashes(dir string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.hashMu.Lock()
	defer s.hashMu.Unlock()
	rows, err := s.readHashes()
	if err != nil || len(rows) == 0 || !filepath.IsAbs(dir) {
		return errResp[string](s.logger, "hashes", apperr.Wrap(apperr.CodeInvalidPath, "请检查哈希库和导出目录。", dir, err))
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	var path string
	if err == nil {
		path, err = saveHashes(dir, data, true)
	}
	if err != nil {
		return errResp[string](s.logger, "hashes", apperr.Wrap(apperr.CodeStateSaveFailed, "无法导出哈希库。", dir, err))
	}
	return okResp(path)
}
