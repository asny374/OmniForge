package fastboot

import (
	"bytes"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const defaultFactoryDownloadLimit int64 = 512 << 20

type factoryImageMapping struct {
	filename string
	rawCRC   bool
}

type factoryChecksumProfile struct {
	downloadLimit int64
	aliases       map[string]factoryImageMapping
}

var factoryDownloadAssignment = regexp.MustCompile(`(?m)^[ \t]*max_download_size[ \t]*[+*/-]?=`)
var factoryDownloadBudget = regexp.MustCompile(`(?m)^[ \t]*max_download_size[ \t]*=[ \t]*([0-9]+)([ \t]*\*[ \t]*1024[ \t]*\*[ \t]*1024)?[ \t]*;?[ \t]*(?:#[^\r\n]*)?\r?$`)
var factoryResparseArgument = regexp.MustCompile(`['"] -S ['"][ \t]*\+[ \t]*str\(max_download_size\)`)
var factoryMappingAssignment = regexp.MustCompile(`(?m)^[ \t]*(?:(?:un)?sparse_file_list|file_list)[ \t]*[+*/-]?=`)
var factoryMappingLiteral = regexp.MustCompile(`(?m)^((?:un)?sparse_file_list)[ \t]*=[ \t]*\{([^{}]*)\}[ \t]*\r?$`)
var factoryMappingMerge = regexp.MustCompile(`(?m)^file_list[ \t]*=[ \t]*dict\([ \t]*unsparse_file_list[ \t]*,[ \t]*\*\*sparse_file_list[ \t]*\)[ \t]*\r?$`)
var factoryMappingPair = regexp.MustCompile(`^[ \t\r\n]*['"]([A-Za-z0-9_]+)['"][ \t]*:[ \t]*['"]([A-Za-z0-9_.-]+)['"][ \t\r\n]*(?:,|$)`)
var factoryMappingMutation = regexp.MustCompile(`(?m)^[ \t]*(?:del[ \t]+(?:(?:un)?sparse_file_list|file_list)\b|(?:(?:un)?sparse_file_list|file_list)[ \t]*(?:\[[^\r\n]*\][ \t]*[+*/-]?=|\.(?:update|clear|pop|popitem|setdefault)[ \t]*\())`)

// Read the recognized Python configuration as data. Dynamic expressions and
// ambiguous assignments do not establish a download limit or alias mapping.
func readFactoryChecksumProfile(generator []byte) factoryChecksumProfile {
	profile := factoryChecksumProfile{}
	if len(factoryDownloadAssignment.FindAllIndex(generator, 2)) == 1 &&
		bytes.Contains(generator, []byte("flash_gen_resparsecount")) && factoryResparseArgument.Match(generator) {
		if match := factoryDownloadBudget.FindSubmatch(generator); match != nil {
			limit, err := strconv.ParseUint(string(match[1]), 10, 31)
			if len(match[2]) != 0 {
				limit *= 1 << 20
			}
			if err == nil && limit > 0 && limit <= math.MaxInt32 {
				profile.downloadLimit = int64(limit)
			}
		}
	}
	profile.aliases = readFactoryImageMappings(generator)
	return profile
}

func readFactoryImageMappings(generator []byte) map[string]factoryImageMapping {
	literals := factoryMappingLiteral.FindAllSubmatch(generator, 3)
	if !factoryMappingMerge.Match(generator) || len(literals) != 2 || bytes.Equal(literals[0][1], literals[1][1]) ||
		len(factoryMappingAssignment.FindAllIndex(generator, 4)) != 3 || factoryMappingMutation.Match(generator) {
		return nil
	}
	aliases := make(map[string]factoryImageMapping)
	for _, literal := range literals {
		content := bytes.TrimSpace(literal[2])
		rawCRC := string(literal[1]) == "unsparse_file_list"
		for len(content) > 0 {
			pair := factoryMappingPair.FindSubmatchIndex(content)
			if pair == nil {
				return nil
			}
			key, filename := strings.ToLower(string(content[pair[2]:pair[3]])), strings.ToLower(string(content[pair[4]:pair[5]]))
			// Keep the quoted strings literal and confined to the images directory.
			if content[pair[2]-1] != content[pair[3]] || content[pair[4]-1] != content[pair[5]] ||
				filename == "." || filename == ".." || strings.HasSuffix(filename, ".") {
				return nil
			}
			if _, duplicate := aliases[key]; duplicate {
				return nil
			}
			aliases[key] = factoryImageMapping{filename, rawCRC}
			content = bytes.TrimSpace(content[pair[1]:])
		}
	}
	return aliases
}

func (profile factoryChecksumProfile) crcKeys(filename, stem string, entries map[string]checksumEntry) (keys, unmapped []string) {
	for key := range entries {
		mapping, mapped := profile.aliases[key]
		switch {
		case mapped && mapping.filename == filename, !mapped && key == stem:
			keys = append(keys, key)
		case !mapped && (key == stem+"_a" || key == stem+"_b" || key == stem+"_ab"):
			unmapped = append(unmapped, key)
		}
	}
	slices.Sort(keys)
	slices.Sort(unmapped)
	return keys, unmapped
}
