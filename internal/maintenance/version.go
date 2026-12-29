package maintenance

import (
	"regexp"
	"strconv"
	"strings"
)

// Build kinds reported to the panel and to automation. Only a clean release
// or prerelease tag can be ordered against published releases.
const (
	BuildRelease     = "release"
	BuildPrerelease  = "prerelease"
	BuildDevelopment = "development"
)

// git describe output ("-3-gabc1234"), an uncommitted tree ("-dirty"), a bare
// commit or "dev" all identify a locally built program, not a published tag.
var describeSuffix = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]{7,40}(-dirty)?|-dirty)$`)

// BuildKind classifies a version string. The display commit suffix added by
// buildinfo.String is ignored.
func BuildKind(value string) string {
	version := CanonicalReleaseVersion(value)
	if version == "" || describeSuffix.MatchString(version) {
		return BuildDevelopment
	}
	if strings.Contains(version, "-") {
		return BuildPrerelease
	}
	return BuildRelease
}

// CompareVersions orders two release tags using semantic version precedence:
// a prerelease sorts before its release, numeric identifiers sort numerically.
// The second result is false when either value is not a release tag.
func CompareVersions(a, b string) (int, bool) {
	if !versionPattern.MatchString(a) || !versionPattern.MatchString(b) {
		return 0, false
	}
	coreA, preA, _ := strings.Cut(a[1:], "-")
	coreB, preB, _ := strings.Cut(b[1:], "-")
	numbersA, numbersB := strings.Split(coreA, "."), strings.Split(coreB, ".")
	for i := 0; i < 3; i++ {
		if c := compareNumeric(numbersA[i], numbersB[i]); c != 0 {
			return c, true
		}
	}
	if preA == "" || preB == "" {
		switch {
		case preA == preB:
			return 0, true
		case preA == "":
			return 1, true
		}
		return -1, true
	}
	partsA, partsB := strings.Split(preA, "."), strings.Split(preB, ".")
	for i := 0; i < len(partsA) && i < len(partsB); i++ {
		x, y := partsA[i], partsB[i]
		numericX, numericY := isNumeric(x), isNumeric(y)
		var c int
		switch {
		case numericX && numericY:
			c = compareNumeric(x, y)
		case numericX:
			c = -1
		case numericY:
			c = 1
		default:
			c = strings.Compare(x, y)
		}
		if c != 0 {
			return c, true
		}
	}
	return compareInt(len(partsA), len(partsB)), true
}

func isNumeric(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// compareNumeric avoids overflow for arbitrarily long digit strings.
func compareNumeric(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return compareInt(len(a), len(b))
	}
	return strings.Compare(a, b)
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// SchemaRefusal is the installer's machine-readable preflight result.
type SchemaRefusal struct{ Database, Target int }

var schemaRefusalPattern = regexp.MustCompile(`^schema_too_new database=([0-9]{1,6}) target=([0-9]{1,6})\n?$`)

// ParseSchemaRefusal accepts only the fixed single-line report format.
func ParseSchemaRefusal(report string) (SchemaRefusal, bool) {
	m := schemaRefusalPattern.FindStringSubmatch(report)
	if m == nil {
		return SchemaRefusal{}, false
	}
	database, _ := strconv.Atoi(m[1])
	target, _ := strconv.Atoi(m[2])
	return SchemaRefusal{Database: database, Target: target}, true
}
