package sessionmeta

import (
	"os"
	"os/user"
	"strings"
)

// Operator identifies the local user and, when available, their short hostname.
func Operator() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	host, err := os.Hostname()
	if err != nil {
		return name
	}
	short, _, _ := strings.Cut(host, ".")
	if short == "" {
		return name
	}
	return name + "@" + short
}
