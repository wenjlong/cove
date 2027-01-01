package proc

import (
	"os/exec"

	"cove/internal/process"
)

// Process wraps an exec.Cmd with isolated process-group lifecycle management.
type Process struct {
	*exec.Cmd
	group processGroup
}

// New wraps cmd in a Process with console-window hiding enabled on Windows.
func New(cmd *exec.Cmd) *Process {
	process.HideConsoleWindow(cmd)
	return &Process{Cmd: cmd}
}

// Start launches the command inside its own process group.
func (p *Process) Start() error {
	if p.Cancel != nil {
		p.Cancel = p.Kill
	}
	return p.startGroup()
}

// Wait waits for the command to exit and releases its process group handle.
func (p *Process) Wait() error {
	defer p.Release()
	return p.Cmd.Wait()
}

// Run starts the command and waits for it to exit.
func (p *Process) Run() error {
	if err := p.Start(); err != nil {
		return err
	}
	return p.Wait()
}

// Terminate sends a graceful termination signal when supported by the platform.
func (p *Process) Terminate() bool {
	return p.terminate()
}

// Kill forcefully terminates the entire process group.
func (p *Process) Kill() error {
	return p.kill()
}

// Release releases any OS handles associated with the process group.
func (p *Process) Release() {
	p.releaseGroup()
}
