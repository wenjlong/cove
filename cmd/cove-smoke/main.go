// Command cove-smoke builds `cove-serve` with `-tags smoke` and runs
// deterministic, isolated end-to-end smoke checks against real local
// `cove-serve` and `cove-serve relay` subprocesses.
//
// Zero network access, zero real AI CLI calls, zero writes outside a temporary
// directory (isolated via COVE_PREFS_PATH and COVE_BOTS_DIR).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type flowResult struct {
	Name     string
	Duration time.Duration
	Evidence []string
	Err      error
}

func renderReport(format string, results []flowResult) {
	if format == "markdown" {
		fmt.Println("### Smoke Verification (`cmd/cove-smoke`)")
		fmt.Println()
		fmt.Println("| Flow | Status | Duration | Evidence |")
		fmt.Println("| --- | --- | --- | --- |")
		for _, r := range results {
			status := "PASS"
			ev := strings.Join(r.Evidence, "; ")
			if r.Err != nil {
				status = "FAIL"
				ev = r.Err.Error()
			}
			ev = strings.ReplaceAll(ev, "\r\n", " ")
			ev = strings.ReplaceAll(ev, "\n", " ")
			ev = strings.ReplaceAll(ev, "\r", " ")
			ev = strings.ReplaceAll(ev, "|", "\\|")
			fmt.Printf("| `%s` | %s | %s | %s |\n", r.Name, status, r.Duration.Round(time.Millisecond), ev)
		}
		return
	}

	for _, r := range results {
		status := "PASS"
		if r.Err != nil {
			status = "FAIL"
		}
		fmt.Printf("[%s] %s (%s)\n", status, r.Name, r.Duration.Round(time.Millisecond))
		for _, ev := range r.Evidence {
			fmt.Printf("  - %s\n", ev)
		}
		if r.Err != nil {
			fmt.Printf("  error: %v\n", r.Err)
		}
	}
}

func main() {
	flowFlag := flag.String("flow", "all", "Smoke flow to run: all, local-turn, relay, bot-trigger")
	formatFlag := flag.String("format", "text", "Output format: text, markdown")
	keep := flag.Bool("keep", false, "Keep temporary working directory after exit")
	timeout := flag.Duration("timeout", 45*time.Second, "Per-flow timeout")
	flag.Parse()

	var selected []string
	switch *flowFlag {
	case "all":
		selected = []string{"local-turn", "relay", "bot-trigger"}
	case "local-turn", "relay", "bot-trigger":
		selected = []string{*flowFlag}
	default:
		fmt.Fprintf(os.Stderr, "unknown --flow %q (expected all, local-turn, relay, or bot-trigger)\n", *flowFlag)
		os.Exit(2)
	}
	if *formatFlag != "text" && *formatFlag != "markdown" {
		fmt.Fprintf(os.Stderr, "unknown --format %q (expected text or markdown)\n", *formatFlag)
		os.Exit(2)
	}

	// Keep the temp path short so Unix domain sockets (background/core.sock)
	// stay well under macOS's 104-byte sockaddr_un.sun_path limit.
	tmpBase := ""
	if runtime.GOOS == "darwin" && len(os.TempDir()) > 20 {
		tmpBase = "/tmp"
	}
	tmpDir, err := os.MkdirTemp(tmpBase, "cs-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	if *keep {
		fmt.Fprintf(os.Stderr, "cove-smoke temp dir (kept): %s\n", tmpDir)
	} else {
		defer os.RemoveAll(tmpDir)
	}

	bin, err := buildSmokeBinary(tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	runners := map[string]func(context.Context, string, string) ([]string, error){
		"local-turn":  runLocalTurnFlow,
		"relay":       runRelayFlow,
		"bot-trigger": runBotTriggerFlow,
	}

	results := make([]flowResult, 0, len(selected))
	failed := false
	for _, name := range selected {
		if rootCtx.Err() != nil {
			results = append(results, flowResult{
				Name: name,
				Err:  fmt.Errorf("cancelled: %w", rootCtx.Err()),
			})
			failed = true
			continue
		}
		ctx, cancel := context.WithTimeout(rootCtx, *timeout)
		start := time.Now()
		ev, err := runners[name](ctx, bin, tmpDir)
		dur := time.Since(start)
		cancel()
		results = append(results, flowResult{
			Name:     name,
			Duration: dur,
			Evidence: ev,
			Err:      err,
		})
		if err != nil {
			failed = true
		}
	}

	renderReport(*formatFlag, results)
	if failed {
		os.Exit(1)
	}
}
