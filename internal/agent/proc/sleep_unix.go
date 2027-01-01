//go:build !windows

package proc

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

// InhibitSleep blocks idle system sleep until ctx is cancelled.
func InhibitSleep(ctx context.Context) error {
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid())).Run()
	}
	// EOF releases the inhibitor even if Cove exits without cancelling the context.
	cmd := exec.CommandContext(ctx, "systemd-inhibit", "--what=idle:sleep", "--who=Cove", "--why=Agent running", "/bin/cat")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	return cmd.Run()
}
