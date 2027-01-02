//go:build !smoke

package remote

import (
	"cove/internal/agent"
	"cove/internal/harness"
)

func newServeRuntime(preventSleep bool) (agent.Runner, harness.Registry) {
	runner := agent.NewExecRunner()
	runner.SetPreventSleep(preventSleep)
	registry := agent.NewHarnessRegistry(agent.RegistryOptions{Runner: runner})
	return runner, registry
}
