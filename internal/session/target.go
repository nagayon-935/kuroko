package session

import (
	"os"
	"os/user"
	"path/filepath"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/notifier"
)

// resolveTarget resolves the session's destination once for both the banner
// and the notifications. The ssh_config lookup it may run is skipped when
// neither one is enabled.
func (s *Session) resolveTarget() logger.Target {
	notifying := s.cfg.Notifier.Type == "discord" || s.cfg.Notifier.Type == "slack"
	if !s.cfg.Banner.Enabled && !notifying {
		return logger.Target{}
	}
	t := logger.ResolveTarget(s.args)
	// For commands other than ssh/screen the "target" is the command itself,
	// which the notification already shows as Command.
	if len(s.args) > 0 && t.Alias == filepath.Base(s.args[0]) && t.Hostname == "" {
		t.Alias = ""
	}
	return t
}

// notifyInfo returns what the end notification says about the session. A
// signal can end the session before Run filled in s.info, and the command
// line is always known, so it is never sent empty.
func (s *Session) notifyInfo() notifier.SessionInfo {
	info := s.info
	if info.Args == nil {
		info.Args = s.args
	}
	return info
}

// operatorName returns the local user name of whoever runs kuroko, or "" if
// it cannot be determined.
func operatorName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}
