package scheme

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// MatchInput describes a ROM package being inspected for scheme auto-matching.
type MatchInput struct {
	PackageFeatures []string `json:"packageFeatures"`
	Model           string   `json:"model"`
	Version         string   `json:"version"`
}

// MatchedScheme records a matching scheme along with its priority breakdown.
type MatchedScheme struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Builtin      bool   `json:"builtin"`
	Specificity  int    `json:"specificity"`
	Reason       string `json:"reason"`
	ScopeSummary string `json:"scopeSummary"`
}

// MatchResult summarizes candidate schemes ranked strictly by Spec Section 4:
// 1. User scheme > Builtin scheme
// 2. Narrower scope > Wider scope
// 3. Unresolved top-rank ties set Conflict=true instead of guessing.
type MatchResult struct {
	Candidates []MatchedScheme `json:"candidates"`
	Selected   *MatchedScheme  `json:"selected,omitempty"`
	Conflict   bool            `json:"conflict"`
}

// MatchSchemes evaluates all available schemes against a package descriptor.
func MatchSchemes(entries []Entry, input MatchInput) MatchResult {
	var matched []MatchedScheme
	for _, entry := range entries {
		ok, score, reason := matchOne(entry.Document.AppliesTo, input)
		if !ok {
			continue
		}
		matched = append(matched, MatchedScheme{
			ID:           entry.ID,
			Name:         entry.Document.Meta.Name,
			Builtin:      entry.Builtin,
			Specificity:  score,
			Reason:       reason,
			ScopeSummary: summarizeScope(entry.Document.AppliesTo),
		})
	}
	if len(matched) == 0 {
		return MatchResult{Candidates: []MatchedScheme{}}
	}
	slices.SortFunc(matched, func(a, b MatchedScheme) int {
		if a.Builtin != b.Builtin {
			if !a.Builtin {
				return -1
			}
			return 1
		}
		if a.Specificity != b.Specificity {
			if a.Specificity > b.Specificity {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	result := MatchResult{Candidates: matched}
	if len(matched) >= 2 && matched[0].Builtin == matched[1].Builtin && matched[0].Specificity == matched[1].Specificity {
		result.Conflict = true
		return result
	}
	best := matched[0]
	result.Selected = &best
	return result
}

func matchOne(applies AppliesTo, input MatchInput) (bool, int, string) {
	score := 0
	var reasons []string

	// 1. Package features: every required pattern must match at least one observed feature.
	for _, pat := range applies.PackageFeatures {
		if !matchesAnyFeature(pat, input.PackageFeatures) {
			return false, 0, ""
		}
		score++
	}
	if len(applies.PackageFeatures) > 0 {
		reasons = append(reasons, "命中包结构特征")
	}

	// 2. Models: empty means any model; non-empty must match input.Model.
	if len(applies.Models) > 0 {
		model := strings.TrimSpace(input.Model)
		if model == "" {
			return false, 0, ""
		}
		found := false
		for _, candidate := range applies.Models {
			if strings.EqualFold(strings.TrimSpace(candidate), model) {
				found = true
				break
			}
		}
		if !found {
			return false, 0, ""
		}
		score += 4
		reasons = append(reasons, "限定机型命中")
	}

	// 3. Version range: empty means any version.
	if vr := strings.TrimSpace(applies.VersionRange); vr != "" {
		ver := strings.TrimSpace(input.Version)
		if ver == "" || !matchVersionRange(vr, ver) {
			return false, 0, ""
		}
		score += 2
		reasons = append(reasons, "限定版本区间命中")
	}

	if len(reasons) == 0 {
		reasons = append(reasons, "通用兜底范围")
	}
	return true, score, strings.Join(reasons, " · ")
}

func matchesAnyFeature(pattern string, features []string) bool {
	lowPat := strings.ToLower(strings.TrimSpace(pattern))
	if lowPat == "" {
		return true
	}
	for _, f := range features {
		lowF := strings.ToLower(strings.TrimSpace(f))
		if lowF == lowPat {
			return true
		}
		if strings.HasSuffix(lowPat, "/") && (strings.HasPrefix(lowF, lowPat) || strings.Contains(lowF, "/"+lowPat)) {
			return true
		}
		if matched, err := path.Match(lowPat, lowF); err == nil && matched {
			return true
		}
		if matched, err := path.Match(lowPat, path.Base(lowF)); err == nil && matched {
			return true
		}
	}
	return false
}

func matchVersionRange(expr, version string) bool {
	clauses := strings.Split(expr, ",")
	for _, raw := range clauses {
		clause := strings.TrimSpace(raw)
		if clause == "" {
			continue
		}
		switch {
		case strings.HasPrefix(clause, ">="):
			if compareVersionStrings(version, strings.TrimSpace(clause[2:])) < 0 {
				return false
			}
		case strings.HasPrefix(clause, "<="):
			if compareVersionStrings(version, strings.TrimSpace(clause[2:])) > 0 {
				return false
			}
		case strings.HasPrefix(clause, ">"):
			if compareVersionStrings(version, strings.TrimSpace(clause[1:])) <= 0 {
				return false
			}
		case strings.HasPrefix(clause, "<"):
			if compareVersionStrings(version, strings.TrimSpace(clause[1:])) >= 0 {
				return false
			}
		case strings.ContainsAny(clause, "*?"):
			matched, err := path.Match(strings.ToLower(clause), strings.ToLower(version))
			if err != nil || !matched {
				return false
			}
		default:
			if !strings.EqualFold(clause, version) {
				return false
			}
		}
	}
	return true
}

func compareVersionStrings(a, b string) int {
	pa := extractNumericVersionParts(a)
	pb := extractNumericVersionParts(b)
	if len(pa) == 0 || len(pb) == 0 {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	}
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

func extractNumericVersionParts(v string) []int {
	var parts []int
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			if n, err := strconv.Atoi(cur.String()); err == nil {
				parts = append(parts, n)
			}
			cur.Reset()
		}
	}
	for _, r := range v {
		if r >= '0' && r <= '9' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return parts
}

func summarizeScope(applies AppliesTo) string {
	var parts []string
	if len(applies.PackageFeatures) > 0 {
		parts = append(parts, "特征:"+strings.Join(applies.PackageFeatures, ","))
	}
	if len(applies.Models) > 0 {
		parts = append(parts, "机型:"+strings.Join(applies.Models, ","))
	} else {
		parts = append(parts, "不限机型")
	}
	if strings.TrimSpace(applies.VersionRange) != "" {
		parts = append(parts, "版本:"+applies.VersionRange)
	} else {
		parts = append(parts, "不限版本")
	}
	return strings.Join(parts, " · ")
}
