package fastboot

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

type FactoryChecksumUpdate struct {
	Manifest      string `json:"manifest"`
	Target        string `json:"target"`
	Entry         string `json:"entry"`
	Algorithm     string `json:"algorithm"`
	Before        string `json:"before"`
	After         string `json:"after"`
	DownloadLimit int64  `json:"downloadLimit,omitempty"`
}

type FactoryChecksumIssue struct {
	Manifest string `json:"manifest"`
	Target   string `json:"target,omitempty"`
	Entry    string `json:"entry,omitempty"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

type checksumEntry struct {
	start, end int
	value      string
	separator  string
}

type factoryChecksumManifest struct {
	data    []byte
	entries map[string]checksumEntry
	kind    string
}

func readFactoryChecksumManifest(name string, data []byte) factoryChecksumManifest {
	manifest := factoryChecksumManifest{data: data, kind: strings.ToLower(path.Base(name))}
	switch manifest.kind {
	case "md5sum.xml":
		manifest.entries = readFactoryMD5(data)
	case "crclist.txt", "sparsecrclist.txt":
		manifest.entries = readFactoryCRC(data, manifest.kind == "sparsecrclist.txt")
	}
	return manifest
}

type factoryChecksumPlan struct {
	bodies    map[string][]byte
	unchecked map[string]bool
	updates   []FactoryChecksumUpdate
	issues    []FactoryChecksumIssue
}

type fileChecksums struct {
	md5, crc32, sparseCRC string
}

func readFileChecksums(ctx context.Context, reader io.Reader, downloadLimit int64) (fileChecksums, string, error) {
	md5Hash, crcHash, shaHash := md5.New(), crc32.NewIEEE(), sha256.New()
	tee := io.TeeReader(&scanReader{ctx: ctx, source: reader}, io.MultiWriter(md5Hash, crcHash, shaHash))
	var sparseCRC string
	if downloadLimit > 0 {
		crc, count, err := sparse.MeasureResparse(ctx, tee, downloadLimit)
		if err == nil {
			sparseCRC = fmt.Sprintf("0x%x %d", crc, count)
		}
	}
	_, err := io.Copy(io.Discard, tee)
	return fileChecksums{
		md5: hex.EncodeToString(md5Hash.Sum(nil)), crc32: fmt.Sprintf("0x%x", crcHash.Sum32()), sparseCRC: sparseCRC,
	}, hex.EncodeToString(shaHash.Sum(nil)), err
}

// Recalculate digest entries only when the original value proves that an
// archive member is the file described by that entry.
func planFactoryChecksums(ctx context.Context, preview Preview, updates map[string]preparedReplacement, dirs map[string]bool, progress func(int)) (factoryChecksumPlan, error) {
	plan := factoryChecksumPlan{bodies: make(map[string][]byte), unchecked: make(map[string]bool)}
	addIssue := func(manifest, key, target, code, message, expected, actual string) {
		plan.unchecked[manifest] = true
		issue := FactoryChecksumIssue{manifest, target, key, code, message, expected, actual}
		if !slices.Contains(plan.issues, issue) {
			plan.issues = append(plan.issues, issue)
		}
	}
	manifests := make(map[string]factoryChecksumManifest)
	foldedNames := make(map[string]string)
	var manifestNames []string
	for name := range preview.checksumFiles {
		if factoryChecksumList(name, dirs) {
			manifestNames = append(manifestNames, name)
		}
	}
	slices.Sort(manifestNames)
	for _, name := range manifestNames {
		manifest := readFactoryChecksumManifest(name, preview.checksumFiles[name])
		folded := strings.ToLower(name)
		plan.unchecked[name] = false
		if previous, duplicate := foldedNames[folded]; duplicate {
			manifest.entries = nil
			other := manifests[previous]
			other.entries = nil
			manifests[previous] = other
			addIssue(previous, "", "", "ambiguous_manifest", "清单路径存在大小写冲突。", "", "")
			addIssue(name, "", "", "ambiguous_manifest", "清单路径存在大小写冲突。", "", "")
		} else if manifest.entries == nil {
			addIssue(name, "", "", "unreadable_manifest", "清单格式无法识别或条目存在歧义。", "", "")
		}
		foldedNames[folded] = name
		manifests[name] = manifest
	}

	type imageReference struct {
		manifest, member, key string
	}
	var originals []Image
	var references []imageReference
	resparseLimits := make(map[string]int64)
	profiles := make(map[string]factoryChecksumProfile)
	imageNames := make(map[string]int)
	for _, image := range preview.Images {
		imageNames[strings.ToLower(image.Member)]++
	}
	for _, image := range preview.Images {
		update, selected := updates[image.Member]
		if !selected {
			continue
		}
		start := len(references)
		imageDir := path.Dir(image.Member)
		profile, known := profiles[imageDir]
		if !known {
			profile = readFactoryChecksumProfile(lookupGeneratorScript(preview.checksumFiles, path.Dir(imageDir)))
			profiles[imageDir] = profile
		}
		lowerName := strings.ToLower(image.Name)
		stem, ordinary := strings.CutSuffix(lowerName, ".img")
		for _, manifestName := range manifestNames {
			manifest := manifests[manifestName]
			if manifest.entries == nil {
				continue
			}
			var keys []string
			if manifest.kind == "md5sum.xml" {
				if !md5CoversDirectory(manifestName, imageDir) {
					continue
				}
				if _, found := manifest.entries[lowerName]; found {
					keys = []string{lowerName}
				}
			} else {
				if path.Dir(manifestName) != imageDir {
					continue
				}
				var unmapped []string
				keys, unmapped = profile.crcKeys(lowerName, stem, manifest.entries)
				for _, key := range unmapped {
					addIssue(manifestName, key, image.Member, "unknown_alias", "包内生成脚本缺少该别名的明确镜像映射。", "", "")
				}
			}
			if !ordinary || imageNames[strings.ToLower(image.Member)] != 1 {
				addIssue(manifestName, "", image.Member, "ambiguous_image", "未确认单一镜像路径或镜像由多个归档成员组成。", "", "")
				continue
			}
			limit := profile.downloadLimit
			if limit == 0 {
				limit = defaultFactoryDownloadLimit
			}
			originalLarge, replacementLarge := image.Bytes >= limit, update.change.NewBytes >= limit
			for _, key := range keys {
				alwaysRaw := profile.aliases[key].rawCRC
				if manifest.kind == "sparsecrclist.txt" {
					switch {
					case profile.downloadLimit == 0:
						addIssue(manifestName, key, image.Member, "unknown_download_limit", "包内未声明可识别的 Sparse 下载上限。", "", "")
						continue
					case !image.Sparse || alwaysRaw || originalLarge != replacementLarge:
						addIssue(manifestName, key, image.Member, "sparse_layout_changed", "镜像格式、校验分组或大小跨越了清单类型边界。", "", "")
						continue
					}
					resparseLimits[image.Member] = limit
				} else if manifest.kind == "crclist.txt" && !alwaysRaw && image.Sparse && (originalLarge || replacementLarge) {
					addIssue(manifestName, key, image.Member, "sparse_layout_changed", "Sparse 镜像达到下载上限，当前普通 CRC 行需要重新确认清单类型。", "", "")
					continue
				}
				references = append(references, imageReference{manifestName, image.Member, key})
			}
		}
		if len(references) != start {
			originals = append(originals, image)
		}
	}
	if len(originals) == 0 {
		return plan, nil
	}
	before, after := make(map[string]fileChecksums), make(map[string]fileChecksums)
	err := ExtractSelection(ctx, preview, originals, progress, func(image Image, input io.Reader) error {
		digests, _, err := readFileChecksums(ctx, input, resparseLimits[image.Member])
		before[image.Member] = digests
		return err
	})
	if err != nil {
		return plan, err
	}
	for _, image := range originals {
		update := updates[image.Member]
		input := io.NewSectionReader(update.file, 0, update.change.NewBytes)
		digests, sum, err := readFileChecksums(ctx, input, resparseLimits[image.Member])
		if err != nil {
			return plan, err
		}
		if sum != update.change.SHA256 {
			return plan, apperr.New(apperr.CodeCorruptedInput, "替换镜像在计算厂商摘要时发生变化。", image.Member)
		}
		after[image.Member] = digests
	}

	edits := make(map[string]map[string]FactoryChecksumUpdate)
	add := func(manifest, key, target, algorithm, old, next string) {
		entry := manifests[manifest].entries[key]
		if old == "" || next == "" {
			addIssue(manifest, key, target, "unmeasurable_image", "无法计算对应格式的摘要或分片数。", "", "")
			return
		}
		if entry.value != old {
			addIssue(manifest, key, target, "original_mismatch", "原清单值与原镜像实测值不一致。", entry.value, old)
			return
		}
		if old != next {
			if edits[manifest] == nil {
				edits[manifest] = make(map[string]FactoryChecksumUpdate)
			}
			update := FactoryChecksumUpdate{Manifest: manifest, Target: target, Entry: key, Algorithm: algorithm, Before: old, After: next}
			if algorithm == "sparsecrc32" {
				update.DownloadLimit = resparseLimits[target]
			}
			edits[manifest][key] = update
		}
	}
	for _, ref := range references {
		old, next := before[ref.member], after[ref.member]
		switch manifests[ref.manifest].kind {
		case "crclist.txt":
			add(ref.manifest, ref.key, ref.member, "crc32", old.crc32, next.crc32)
		case "sparsecrclist.txt":
			add(ref.manifest, ref.key, ref.member, "sparsecrc32", old.sparseCRC, next.sparseCRC)
		case "md5sum.xml":
			add(ref.manifest, ref.key, ref.member, "md5", old.md5, next.md5)
		}
	}
	for _, name := range manifestNames {
		manifest := manifests[name]
		if manifest.kind == "md5sum.xml" || len(edits[name]) == 0 {
			continue
		}
		key := strings.ToLower(path.Base(name))
		oldMD5 := fmt.Sprintf("%x", md5.Sum(manifest.data))
		var dependents []string
		for _, candidate := range manifestNames {
			other := manifests[candidate]
			if other.kind != "md5sum.xml" || !md5CoversDirectory(candidate, path.Dir(name)) {
				continue
			}
			entry, linked := other.entries[key]
			if other.entries == nil || (linked && entry.value != oldMD5) {
				// A CRC rewrite must not leave a dependent MD5 entry stale.
				delete(edits, name)
				addIssue(name, key, candidate, "dependent_md5_conflict", "依赖该 CRC 清单的 MD5 记录无法验证。", entry.value, oldMD5)
				addIssue(candidate, key, name, "dependent_md5_conflict", "原 CRC 文件的 MD5 记录无法验证。", entry.value, oldMD5)
				break
			}
			if linked {
				dependents = append(dependents, candidate)
			}
		}
		if len(edits[name]) == 0 {
			continue
		}
		body, _ := renderFactoryChecksums(manifest, edits[name])
		for _, dependent := range dependents {
			add(dependent, key, name, "md5", oldMD5, fmt.Sprintf("%x", md5.Sum(body)))
		}
	}
	for _, name := range manifestNames {
		if len(edits[name]) != 0 {
			body, changes := renderFactoryChecksums(manifests[name], edits[name])
			plan.bodies[name] = body
			plan.updates = append(plan.updates, changes...)
		}
	}
	return plan, nil
}

func lookupGeneratorScript(files map[string][]byte, scriptDir string) []byte {
	var matched []byte
	count := 0
	for member, data := range files {
		dir := path.Dir(member)
		if dir == "." {
			dir = ""
		}
		if scriptDir == "." {
			scriptDir = ""
		}
		if dir == scriptDir && strings.EqualFold(path.Base(member), "flash_gen_crc_list.py") {
			matched = data
			count++
		}
	}
	if count != 1 {
		return nil
	}
	return matched
}

func md5CoversDirectory(manifest, imageDir string) bool {
	dir := path.Dir(manifest)
	return dir == imageDir || path.Join(dir, "images") == imageDir
}

func renderFactoryChecksums(manifest factoryChecksumManifest, edits map[string]FactoryChecksumUpdate) ([]byte, []FactoryChecksumUpdate) {
	keys := make([]string, 0, len(edits))
	for key := range edits {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int { return manifest.entries[a].start - manifest.entries[b].start })
	var result bytes.Buffer
	changes := make([]FactoryChecksumUpdate, 0, len(keys))
	start := 0
	for _, key := range keys {
		entry, update := manifest.entries[key], edits[key]
		result.Write(manifest.data[start:entry.start])
		value := update.After
		if entry.separator != "" {
			value = strings.Replace(value, " ", entry.separator, 1)
		}
		result.WriteString(value)
		start = entry.end
		changes = append(changes, update)
	}
	result.Write(manifest.data[start:])
	return result.Bytes(), changes
}

var crcLine = regexp.MustCompile(`^([a-zA-Z0-9_]+)[ \t]+(0[xX][a-fA-F0-9]{1,8})[ \t]*$`)
var sparseCRCLine = regexp.MustCompile(`^([a-zA-Z0-9_]+)[ \t]+(0[xX][a-fA-F0-9]{1,8})[ \t]+([0-9]+)[ \t]*$`)

func readFactoryCRC(data []byte, sparse bool) map[string]checksumEntry {
	header, pattern := "CRC-LIST", crcLine
	if sparse {
		header, pattern = "SPARSECRC-LIST", sparseCRCLine
	}
	lines := bytes.Split(data, []byte("\n"))
	if strings.TrimSpace(string(lines[0])) != header {
		return nil
	}
	entries := make(map[string]checksumEntry)
	offset := len(lines[0]) + 1
	for _, line := range lines[1:] {
		if len(bytes.TrimSpace(line)) > 0 {
			match := pattern.FindSubmatchIndex(bytes.TrimSuffix(line, []byte("\r")))
			if match == nil {
				return nil
			}
			key := strings.ToLower(string(line[match[2]:match[3]]))
			if _, duplicate := entries[key]; duplicate {
				return nil
			}
			value, err := strconv.ParseUint(string(line[match[4]+2:match[5]]), 16, 32)
			if err != nil {
				return nil
			}
			entry := checksumEntry{start: offset + match[4], end: offset + match[5], value: fmt.Sprintf("0x%x", value)}
			if sparse {
				count, err := strconv.ParseUint(string(line[match[6]:match[7]]), 10, 31)
				if err != nil || count == 0 {
					return nil
				}
				entry.end = offset + match[7]
				entry.value += fmt.Sprintf(" %d", count)
				entry.separator = string(line[match[5]:match[6]])
			}
			entries[key] = entry
		}
		offset += len(line) + 1
	}
	return entries
}

func readFactoryMD5(data []byte) map[string]checksumEntry {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	entries := make(map[string]checksumEntry)
	var hierarchy []xml.Name
	seenRoot, found := false, false
	for {
		token, err := decoder.Token()
		if err == io.EOF && found {
			return entries
		}
		if err != nil {
			return nil
		}
		switch element := token.(type) {
		case xml.EndElement:
			hierarchy = hierarchy[:len(hierarchy)-1]
		case xml.StartElement:
			if len(hierarchy) == 0 {
				if seenRoot || element.Name != (xml.Name{Local: "root"}) {
					return nil
				}
				seenRoot = true
			}
			if len(hierarchy) == 1 && hierarchy[0] == (xml.Name{Local: "root"}) && element.Name == (xml.Name{Local: "digests"}) {
				if found {
					return nil
				}
				found = true
			}
			if len(hierarchy) != 2 || hierarchy[0] != (xml.Name{Local: "root"}) ||
				hierarchy[1] != (xml.Name{Local: "digests"}) || element.Name != (xml.Name{Local: "digest"}) {
				hierarchy = append(hierarchy, element.Name)
				continue
			}
			offset := int(decoder.InputOffset())
			var content string
			if decoder.DecodeElement(&content, &element) != nil {
				return nil
			}
			var key, algorithm string
			for _, attribute := range element.Attr {
				switch attribute.Name {
				case xml.Name{Local: "name"}:
					key = strings.ToLower(attribute.Value)
				case xml.Name{Local: "hash"}:
					algorithm = strings.ToLower(attribute.Value)
				}
			}
			content = strings.TrimSpace(content)
			end := offset + bytes.IndexByte(data[offset:], '<')
			if end < offset || strings.TrimSpace(string(data[offset:end])) != content ||
				key == "" || key == "." || key == ".." || path.Base(key) != key || strings.ContainsAny(key, "\\:") || algorithm != "md5" || len(content) != 32 {
				return nil
			}
			if _, err := hex.DecodeString(content); err != nil {
				return nil
			}
			if _, duplicate := entries[key]; duplicate {
				return nil
			}
			start := offset + bytes.Index(data[offset:end], []byte(content))
			entries[key] = checksumEntry{start: start, end: start + len(content), value: strings.ToLower(content)}
		}
	}
}
