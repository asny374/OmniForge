package fastboot

import (
	"archive/tar"
	"context"
	"io"
	"path"
	"slices"
	"strings"
)

type FactoryChecksumAuditEntry struct {
	Manifest      string `json:"manifest"`
	Entry         string `json:"entry,omitempty"`
	Target        string `json:"target,omitempty"`
	Algorithm     string `json:"algorithm,omitempty"`
	Status        string `json:"status"`
	Expected      string `json:"expected,omitempty"`
	Actual        string `json:"actual,omitempty"`
	Reason        string `json:"reason,omitempty"`
	DownloadLimit int64  `json:"downloadLimit,omitempty"`
}

type FactoryChecksumAudit struct {
	SourceSHA256 string                      `json:"sourceSha256"`
	Manifests    int                         `json:"manifests"`
	Matched      int                         `json:"matched"`
	Mismatched   int                         `json:"mismatched"`
	Unchecked    int                         `json:"unchecked"`
	Entries      []FactoryChecksumAuditEntry `json:"entries"`
}

// AuditFactoryChecksums checks the archive files referred to by recognized
// manufacturer manifests in one read-only scan, bound to the preview hash.
func AuditFactoryChecksums(ctx context.Context, preview Preview, progress func(int)) (FactoryChecksumAudit, error) {
	report := FactoryChecksumAudit{SourceSHA256: preview.SHA256, Entries: []FactoryChecksumAuditEntry{}}
	dirs := make(map[string]bool)
	for _, img := range preview.Images {
		dirs[path.Dir(img.Member)] = true
	}
	var manifests []string
	folded := make(map[string]int)
	for name := range preview.checksumFiles {
		if factoryChecksumList(name, dirs) {
			manifests = append(manifests, name)
			folded[strings.ToLower(name)]++
		}
	}
	slices.Sort(manifests)
	report.Manifests = len(manifests)

	type fileCheck struct {
		limit   int64
		matches int
		member  string
		digests fileChecksums
	}
	files := make(map[string]*fileCheck)
	lookups := make(map[int][]*fileCheck)
	for _, name := range manifests {
		if err := ctx.Err(); err != nil {
			return FactoryChecksumAudit{}, err
		}
		manifest := readFactoryChecksumManifest(name, preview.checksumFiles[name])
		if manifest.entries == nil || folded[strings.ToLower(name)] != 1 {
			report.Entries = append(report.Entries, FactoryChecksumAuditEntry{
				Manifest: name, Status: "unchecked", Reason: "清单格式无法识别或路径存在歧义。",
			})
			continue
		}
		dir := path.Dir(name)
		profile := readFactoryChecksumProfile(lookupGeneratorScript(preview.checksumFiles, path.Dir(dir)))
		keys := make([]string, 0, len(manifest.entries))
		for key := range manifest.entries {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			row := FactoryChecksumAuditEntry{Manifest: name, Entry: key, Status: "unchecked", Expected: manifest.entries[key].value}
			paths := []string{}
			switch manifest.kind {
			case "md5sum.xml":
				row.Algorithm = "md5"
				paths = append(paths, path.Join(dir, key))
				if images := path.Join(dir, "images"); dirs[images] {
					paths = append(paths, path.Join(images, key))
				}
			case "crclist.txt", "sparsecrclist.txt":
				row.Algorithm = "crc32"
				if manifest.kind == "sparsecrclist.txt" {
					row.Algorithm, row.DownloadLimit = "sparsecrc32", profile.downloadLimit
				}
				if target, mapped := profile.aliases[key]; mapped {
					paths = append(paths, path.Join(dir, target.filename))
					if target.rawCRC && row.Algorithm == "sparsecrc32" {
						row.Reason = "生成脚本将该条目声明为普通 CRC。"
					}
				} else {
					paths = append(paths, path.Join(dir, key+".img"))
				}
				if row.Algorithm == "sparsecrc32" && row.DownloadLimit == 0 {
					row.Reason = "未找到可以核对的 Sparse 下载上限。"
				}
			}
			if row.Reason == "" {
				for _, candidate := range paths {
					key := strings.ToLower(candidate)
					check := files[key]
					if check == nil {
						check = &fileCheck{}
						files[key] = check
					}
					check.limit = max(check.limit, row.DownloadLimit)
					lookups[len(report.Entries)] = append(lookups[len(report.Entries)], check)
				}
			}
			report.Entries = append(report.Entries, row)
		}
	}

	sum, err := scan(ctx, preview.Source, progress, func(header *tar.Header, body io.Reader) error {
		member, regular := regularMember(header)
		check := files[strings.ToLower(member)]
		if !regular || check == nil {
			return nil
		}
		check.matches++
		if check.matches > 1 {
			return nil
		}
		check.member = member
		var err error
		check.digests, _, err = readFileChecksums(ctx, body, check.limit)
		return err
	})
	if err != nil {
		return FactoryChecksumAudit{}, err
	}
	if sum != preview.SHA256 {
		return FactoryChecksumAudit{}, changedArchive(preview.Source)
	}
	for i := range report.Entries {
		row := &report.Entries[i]
		if row.Reason == "" {
			var selected *fileCheck
			matches := 0
			for _, check := range lookups[i] {
				if check.matches != 0 {
					selected = check
					matches += check.matches
				}
			}
			switch {
			case matches == 0:
				row.Reason = "归档中找不到对应文件或明确的别名映射。"
			case matches > 1:
				row.Reason = "归档中存在多个可能对应的文件。"
			default:
				row.Target = selected.member
				switch row.Algorithm {
				case "md5":
					row.Actual = selected.digests.md5
				case "crc32":
					row.Actual = selected.digests.crc32
				case "sparsecrc32":
					row.Actual = selected.digests.sparseCRC
				}
				switch row.Actual {
				case "":
					row.Reason = "无法计算该文件的摘要或分片数。"
				case row.Expected:
					row.Status = "match"
				default:
					row.Status = "mismatch"
				}
			}
		}
		switch row.Status {
		case "match":
			report.Matched++
		case "mismatch":
			report.Mismatched++
		default:
			report.Unchecked++
		}
	}
	return report, nil
}
