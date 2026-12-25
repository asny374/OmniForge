// Package rommeta provides offline ROM model/version-code lookup and
// Windows-safe output filename template rendering (Spec v3 Section 5).
// Unknown values are never fabricated.
package rommeta

import (
	"fmt"
	"regexp"
	"strings"
)

// Info describes offline metadata extracted from a ROM filename, version string,
// or 7-character Xiaomi/HyperOS/MIUI version suffix.
type Info struct {
	RawInput          string   `json:"rawInput"`
	Recognized        bool     `json:"recognized"`
	ModelCode         string   `json:"modelCode,omitempty"`
	ModelName         string   `json:"modelName,omitempty"`
	SystemFamily      string   `json:"systemFamily,omitempty"`
	Version           string   `json:"version,omitempty"`
	VersionCode       string   `json:"versionCode,omitempty"`
	AndroidLetter     string   `json:"androidLetter,omitempty"`
	AndroidVersion    string   `json:"androidVersion,omitempty"`
	DeviceProjectCode string   `json:"deviceProjectCode,omitempty"`
	RegionCode        string   `json:"regionCode,omitempty"`
	RegionLabel       string   `json:"regionLabel,omitempty"`
	CarrierCode       string   `json:"carrierCode,omitempty"`
	CarrierLabel      string   `json:"carrierLabel,omitempty"`
	BuildDate         string   `json:"buildDate,omitempty"`
	Notes             []string `json:"notes,omitempty"`
}

var (
	// Matches Xiaomi fastboot archive prefixes like:
	// polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz
	// houji_global_images_OS1.0.5.0.UNCMIXM_20240220.0000.00_14.0_global_...
	// dada_images_OS4.0.4.0.XOCCNXM_17.0
	fastbootPrefixRe = regexp.MustCompile(`(?i)^([a-z0-9]+?)(?:_(eea_global|in_global|ru_global|id_global|tr_global|tw_global|jp_global|kr_global|lm_global|global))?_images_`)
	fullVersionRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:OS|V)\d+\.\d+\.\d+\.\d+)\.([A-Z]{7})(?:$|[^a-z0-9])`)
	bareSuffixRe     = regexp.MustCompile(`^([A-Z])([A-Z]{2})([A-Z]{2})([A-Z]{2})$`)
	buildDateRe      = regexp.MustCompile(`_(20\d{6})(?:\.\d{4}\.\d{2})?(?:_|$)`)
	androidVerRe     = regexp.MustCompile(`_(\d{1,2}\.\d)(?:_|$)`)
	regionTagRe      = regexp.MustCompile(`(?i)_(cn|global|eea|in|ru|id|tr|tw|jp|kr|lm)(?:_[0-9a-f]{6,}|$)`)
)

// Curated offline Xiaomi / Redmi / POCO codename reference table.
var knownModels = map[string]string{
	"sagit":    "小米 6",
	"dipper":   "小米 8",
	"polaris":  "小米 MIX 2S",
	"cepheus":  "小米 9",
	"umi":      "小米 10",
	"cmi":      "小米 10 Pro",
	"cas":      "小米 10 至尊纪念版",
	"venus":    "小米 11",
	"star":     "小米 11 Pro / Ultra",
	"cupid":    "小米 12",
	"zeus":     "小米 12 Pro",
	"mayfly":   "小米 12S",
	"unicorn":  "小米 12S Pro",
	"thor":     "小米 12S Ultra",
	"fuxi":     "小米 13",
	"nuwa":     "小米 13 Pro",
	"ishtar":   "小米 13 Ultra",
	"houji":    "小米 14",
	"shennong": "小米 14 Pro",
	"aurora":   "小米 14 Ultra",
	"dada":     "小米 15",
	"haotian":  "小米 15 Pro",
	"xuanyuan": "小米 15 Ultra",
	"alioth":   "Redmi K40 / POCO F3",
	"haydn":    "Redmi K40 Pro",
	"rubens":   "Redmi K50",
	"matisse":  "Redmi K50 Pro",
	"ingres":   "Redmi K50 电竞版",
	"diting":   "Redmi K50 至尊版",
	"mondrian": "Redmi K60 / POCO F5 Pro",
	"socrates": "Redmi K60 Pro",
	"corot":    "Redmi K60 至尊版",
	"vermeer":  "Redmi K70 / POCO F6 Pro",
	"manet":    "Redmi K70 Pro",
	"rothko":   "Redmi K70 至尊版",
	"zorn":     "Redmi K80",
	"miro":     "Redmi K80 Pro",
	"peridot":  "Redmi Turbo 3 / POCO F6",
	"marble":   "Redmi Note 12 Turbo / POCO F5",
	"garnet":   "Redmi Note 13 Pro",
	"zircon":   "Redmi Note 13 Pro+",
}

var androidLetters = map[string]string{
	"O": "Android 8",
	"P": "Android 9",
	"Q": "Android 10",
	"R": "Android 11",
	"S": "Android 12",
	"T": "Android 13",
	"U": "Android 14",
	"V": "Android 15",
	"W": "Android 16",
	"X": "Android 17",
}

var regionCodes = map[string]string{
	"CN": "中国大陆版 (CN)",
	"MI": "国际通用版 (Global / MI)",
	"EU": "欧洲版 (EEA / EU)",
	"IN": "印度版 (IN)",
	"RU": "俄罗斯版 (RU)",
	"ID": "印度尼西亚版 (ID)",
	"TR": "土耳其版 (TR)",
	"TW": "中国台湾版 (TW)",
	"JP": "日本版 (JP)",
	"KR": "韩国版 (KR)",
	"LM": "拉丁美洲版 (LM)",
}

var regionTagLabels = map[string]string{
	"cn":         "中国大陆版 (CN)",
	"global":     "国际版 (Global)",
	"eea":        "欧洲版 (EEA)",
	"eea_global": "欧洲版 (EEA)",
	"in":         "印度版 (IN)",
	"in_global":  "印度版 (IN)",
	"ru":         "俄罗斯版 (RU)",
	"ru_global":  "俄罗斯版 (RU)",
	"id":         "印度尼西亚版 (ID)",
	"id_global":  "印度尼西亚版 (ID)",
	"tr":         "土耳其版 (TR)",
	"tr_global":  "土耳其版 (TR)",
	"tw":         "中国台湾版 (TW)",
	"tw_global":  "中国台湾版 (TW)",
	"jp":         "日本版 (JP)",
	"jp_global":  "日本版 (JP)",
	"kr":         "韩国版 (KR)",
	"kr_global":  "韩国版 (KR)",
	"lm":         "拉丁美洲版 (LM)",
	"lm_global":  "拉丁美洲版 (LM)",
}

var carrierCodes = map[string]string{
	"XM": "小米官方公开版 (XM)",
	"VF": "Vodafone 运营商定制版 (VF)",
	"OR": "Orange 运营商定制版 (OR)",
	"HG": "Three / Hutchison 运营商版 (HG)",
	"TF": "Telefónica 运营商版 (TF)",
	"TM": "T-Mobile 运营商版 (TM)",
	"DM": "门店展示机版本 (Demo / DM)",
}

// Inspect parses a ROM file path, filename, version string, 7-char version suffix,
// or known model codename into structured offline metadata.
func Inspect(input string) Info {
	raw := strings.TrimSpace(input)
	info := Info{RawInput: raw}
	if raw == "" {
		return info
	}

	// Accept both separators: input is usually a Windows path, but parsing
	// must not depend on the host OS path rules.
	base := raw
	if idx := strings.LastIndexAny(raw, `/\`); idx >= 0 {
		base = raw[idx+1:]
	}
	stem := stripArchiveExts(base)

	// 1. Parse Xiaomi fastboot filename prefix (<codename>[_<region>]_images_...).
	if m := fastbootPrefixRe.FindStringSubmatch(stem); len(m) >= 2 {
		info.ModelCode = strings.ToLower(m[1])
		info.Recognized = true
		if m[2] != "" {
			tag := strings.ToLower(m[2])
			if label, ok := regionTagLabels[tag]; ok {
				info.RegionLabel = label
			}
		}
	}

	// 2. Parse full version + 7-char suffix (e.g. V12.5.1.0.QDGCNXM or OS4.0.4.0.XOCCNXM).
	if m := fullVersionRe.FindStringSubmatch(stem); len(m) == 3 {
		verNum := strings.ToUpper(m[1])
		suffix := strings.ToUpper(m[2])
		info.Version = verNum + "." + suffix
		info.VersionCode = suffix
		if strings.HasPrefix(verNum, "OS") {
			info.SystemFamily = "HyperOS"
		} else if strings.HasPrefix(verNum, "V") {
			info.SystemFamily = "MIUI"
		}
		info.Recognized = true
		applySuffixBreakdown(&info, suffix)
	} else if bare := strings.ToUpper(strings.TrimSpace(stem)); bareSuffixRe.MatchString(bare) {
		info.VersionCode = bare
		info.Recognized = true
		applySuffixBreakdown(&info, bare)
	}

	// 3. Parse explicit build date, Android version, and region tag from fastboot filename.
	if m := buildDateRe.FindStringSubmatch(stem); len(m) == 2 {
		info.BuildDate = m[1]
	}
	if m := androidVerRe.FindStringSubmatch(stem); len(m) == 2 {
		info.AndroidVersion = "Android " + m[1]
	}
	if info.RegionLabel == "" {
		if m := regionTagRe.FindStringSubmatch(stem); len(m) == 2 {
			if label, ok := regionTagLabels[strings.ToLower(m[1])]; ok {
				info.RegionLabel = label
				if info.RegionCode == "" {
					info.RegionCode = strings.ToUpper(m[1])
				}
			}
		}
	}

	// 4. Bare codename lookup (e.g. user typed "polaris" or "dada").
	if info.ModelCode == "" {
		low := strings.ToLower(strings.TrimSpace(stem))
		if _, ok := knownModels[low]; ok {
			info.ModelCode = low
			info.Recognized = true
		}
	}

	if info.ModelCode != "" {
		if name, ok := knownModels[info.ModelCode]; ok {
			info.ModelName = name
			info.Notes = append(info.Notes, fmt.Sprintf("机型代号 %s 对应 %s", info.ModelCode, name))
		} else {
			info.Notes = append(info.Notes, fmt.Sprintf("识别到机型代号 %s（离线机型表未收录中文营销名）", info.ModelCode))
		}
	}
	if info.SystemFamily != "" && info.Version != "" {
		info.Notes = append(info.Notes, fmt.Sprintf("系统分支：%s · 版本号 %s", info.SystemFamily, info.Version))
	}
	if info.BuildDate != "" {
		info.Notes = append(info.Notes, fmt.Sprintf("包名构建日期：%s", info.BuildDate))
	}
	return info
}

func applySuffixBreakdown(info *Info, suffix string) {
	m := bareSuffixRe.FindStringSubmatch(suffix)
	if len(m) != 5 {
		return
	}
	aLetter, devCode, regCode, carCode := m[1], m[2], m[3], m[4]
	info.AndroidLetter = aLetter
	info.DeviceProjectCode = devCode
	info.RegionCode = regCode
	info.CarrierCode = carCode

	if av, ok := androidLetters[aLetter]; ok {
		if info.AndroidVersion == "" {
			info.AndroidVersion = av
		}
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 1 位 %s：%s", aLetter, av))
	} else {
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 1 位 %s：Android 版本字母（未收录）", aLetter))
	}
	info.Notes = append(info.Notes, fmt.Sprintf("尾码第 2–3 位 %s：机型项目代号", devCode))
	if rl, ok := regionCodes[regCode]; ok {
		info.RegionLabel = rl
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 4–5 位 %s：%s", regCode, rl))
	} else {
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 4–5 位 %s：区域码（未收录）", regCode))
	}
	if cl, ok := carrierCodes[carCode]; ok {
		info.CarrierLabel = cl
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 6–7 位 %s：%s", carCode, cl))
	} else {
		info.Notes = append(info.Notes, fmt.Sprintf("尾码第 6–7 位 %s：渠道/运营商码（未收录）", carCode))
	}
}

func stripArchiveExts(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".tar.gz", ".tgz", ".zip", ".img"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}
