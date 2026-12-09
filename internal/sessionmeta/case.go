package sessionmeta

import "regexp"

var casePattern = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{0,64}$`)

// ValidCase accepts a single-line case ID or the empty (unset) value.
func ValidCase(id string) bool {
	return casePattern.MatchString(id)
}
