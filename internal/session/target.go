package session

import (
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

// notifyInfo uses the same identifiers for both notifications and the log.
func (s *Session) notifyInfo() notifier.SessionInfo {
	return notifier.SessionInfo{
		Args:      s.args,
		Target:    s.target.Alias,
		Address:   s.target.Hostname,
		User:      s.target.User,
		Operator:  s.log.Header.Operator,
		SessionID: s.log.Header.SessionID,
		Case:      s.log.Header.Case,
	}
}
