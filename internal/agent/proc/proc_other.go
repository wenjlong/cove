//go:build !unix && !windows

package proc

import "os"

type processGroup struct{}

func (p *Process) startGroup() error { return p.Cmd.Start() }

func (p *Process) terminate() bool { return false }

func (p *Process) kill() error {
	if p.Process == nil {
		return os.ErrProcessDone
	}
	return p.Process.Kill()
}

func (p *Process) releaseGroup() {}
