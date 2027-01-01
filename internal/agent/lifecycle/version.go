package lifecycle

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	semverExtractRe = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z.])(?:rust-)?v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)`)
	ansiEscapeRe    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

// ExtractVersion extracts the first SemVer version string (without leading "v"
// or "rust-v") from CLI `--version` output or release tags.
func ExtractVersion(raw string) string {
	clean := stripANSI(raw)
	m := semverExtractRe.FindStringSubmatch(clean)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   []string
	valid bool
}

func parseAgentSemver(raw string) parsedSemver {
	v := ExtractVersion(raw)
	if v == "" {
		return parsedSemver{}
	}
	var pre []string
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		preStr := v[idx+1:]
		if preStr != "" {
			pre = strings.Split(preStr, ".")
		}
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return parsedSemver{}
	}
	maj, e1 := strconv.Atoi(parts[0])
	minV, e2 := strconv.Atoi(parts[1])
	pat, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil || maj < 0 || minV < 0 || pat < 0 {
		return parsedSemver{}
	}
	return parsedSemver{major: maj, minor: minV, patch: pat, pre: pre, valid: true}
}

// CompareSemver compares two SemVer strings, returning -1, 0, or +1.
func CompareSemver(a, b string) int {
	va, vb := parseAgentSemver(a), parseAgentSemver(b)
	if !va.valid && !vb.valid {
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	if !va.valid {
		return -1
	}
	if !vb.valid {
		return 1
	}
	if va.major != vb.major {
		return cmpIntVal(va.major, vb.major)
	}
	if va.minor != vb.minor {
		return cmpIntVal(va.minor, vb.minor)
	}
	if va.patch != vb.patch {
		return cmpIntVal(va.patch, vb.patch)
	}
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0
	}
	if len(va.pre) == 0 {
		return 1
	}
	if len(vb.pre) == 0 {
		return -1
	}
	n := min(len(va.pre), len(vb.pre))
	for i := 0; i < n; i++ {
		ai, aErr := strconv.Atoi(va.pre[i])
		bi, bErr := strconv.Atoi(vb.pre[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpIntVal(ai, bi)
			}
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if c := strings.Compare(va.pre[i], vb.pre[i]); c != 0 {
				return c
			}
		}
	}
	return cmpIntVal(len(va.pre), len(vb.pre))
}

// IsNewerVersion reports whether latest is a valid SemVer strictly newer than
// a valid current SemVer.
func IsNewerVersion(current, latest string) bool {
	if !parseAgentSemver(current).valid || !parseAgentSemver(latest).valid {
		return false
	}
	return CompareSemver(current, latest) < 0
}

func cmpIntVal(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
