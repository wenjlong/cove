//go:build unix

package proc

import (
	"errors"
	"os"
	"syscall"
)

type processGroup struct{}

func (p *Process) startGroup() error {
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return p.Cmd.Start()
}

func (p *Process) terminate() bool {
	return p.Process.Signal(syscall.SIGTERM) == nil
}

func (p *Process) kill() error {
	if p.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-p.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func (p *Process) releaseGroup() {}
