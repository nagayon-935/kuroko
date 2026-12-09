package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/sessionmeta"
)

const (
	supervisorPrefix = "KUROKO_HOOKRUN_"
	requestEnv       = supervisorPrefix + "REQUEST"
)

type supervisorRequest struct {
	Command []string
	Info    Info
	Timeout time.Duration
}

// Directory locates hook results independently of the session log directory.
func Directory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return config.PathsForHome(home).Directory, nil
}

// StartAsync transfers a shared lock on the final log to a detached supervisor.
func StartAsync(command []string, info Info, timeout time.Duration) error {
	request, err := json.Marshal(supervisorRequest{command, info, timeout})
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.Open(info.LogPath)
	if err != nil {
		return err
	}
	// Closing our descriptor leaves the shared open file description locked
	// until the child closes fd 3. An explicit LOCK_UN here would release both.
	defer log.Close()
	if err := syscall.Flock(int(log.Fd()), syscall.LOCK_SH); err != nil {
		return err
	}
	cmd := exec.Command(exe, "__hook-run")
	cmd.Env = append(os.Environ(), requestEnv+"="+string(request))
	cmd.ExtraFiles = []*os.File{log}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// All three nil standard streams are connected to /dev/null by os/exec.
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Supervise is the entry point for the private __hook-run subprocess.
func Supervise(args []string) error {
	const lockFD = 3
	syscall.CloseOnExec(lockFD) // hook descendants must never retain the lock
	log := os.NewFile(lockFD, "inherited session log")
	defer log.Close()
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()

	dir, err := Directory()
	if err != nil {
		return err
	}
	return supervise(ctx, args, log, dir)
}

func supervise(ctx context.Context, args []string, log *os.File, dir string) error {
	var err error
	var req supervisorRequest
	err = json.Unmarshal([]byte(os.Getenv(requestEnv)), &req)
	if err == nil {
		err = req.validate(args, log)
	}
	var r Result
	if err == nil {
		r, err = Run(ctx, req.Command, req.Info, req.Timeout, nil)
	} else {
		r = Result{Time: time.Now(), Mode: "async", Exit: -1, OutputTail: err.Error()}
		if sessionIDPattern.MatchString(req.Info.SessionID) {
			r.Session = req.Info.SessionID
		}
	}
	return errors.Join(err, recordResult(dir, r, err != nil))
}

var sessionIDPattern = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

func (r supervisorRequest) validate(args []string, log *os.File) error {
	switch {
	case len(args) != 0:
		return errors.New("__hook-run accepts no arguments")
	case len(r.Command) == 0 || r.Command[0] == "":
		return errors.New("missing hook command")
	case r.Timeout <= 0:
		return errors.New("invalid hook timeout")
	case !sessionIDPattern.MatchString(r.Info.SessionID) || !sessionmeta.ValidCase(r.Info.Case):
		return errors.New("invalid session or case ID")
	case r.Info.Mode != "async" || r.Info.Command == "" || r.Info.Duration < 0 || r.Info.ExitCode < 0 || r.Info.ExitCode > 255:
		return errors.New("invalid session metadata")
	}
	locked, err := log.Stat()
	if err != nil {
		return fmt.Errorf("inherited session log: %w", err)
	}
	path, err := os.Stat(r.Info.LogPath)
	if err != nil {
		return err
	}
	if !locked.Mode().IsRegular() || !os.SameFile(locked, path) {
		return errors.New("inherited descriptor does not match the session log")
	}
	return syscall.Flock(int(log.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
}
