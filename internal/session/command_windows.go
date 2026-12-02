package session

import "strings"

// PowerShell escapes a literal apostrophe by doubling it.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
