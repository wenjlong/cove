package proc

import (
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestSubprocessCancel(t *testing.T) {
	const role = "COVE_TEST_CANCEL_ROLE"
	const address = "COVE_TEST_CANCEL_ADDRESS"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestSubprocessCancel$"}
	switch os.Getenv(role) {
	case "parent":
		child := exec.Command(exe, args...)
		child.Env = append(os.Environ(), role+"=child")
		// A descendant holding stdout open can keep a cancelled turn alive.
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
		return
	case "child":
		conn, err := net.DialTimeout("tcp", os.Getenv(address), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, conn)
		return
	}

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(role, "parent")
	t.Setenv(address, listener.Addr().String())

	cmd := New(exec.CommandContext(t.Context(), exe, args...))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, stdout)
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()
	defer func() { _ = cmd.Kill() }()

	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := cmd.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled subprocess is still waiting on a descendant's output")
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if _, err := conn.Read(data[:]); err == nil || os.IsTimeout(err) {
		t.Fatalf("descendant kept its connection open after cancellation: %v", err)
	}
}
