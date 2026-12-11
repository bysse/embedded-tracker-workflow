package cli

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

func TestSystemdListeners(t *testing.T) {
	if os.Getenv("ET_TEST_ACTIVATION_CHILD") == "1" {
		_ = os.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
		ls, err := systemdListeners()
		if err != nil || len(ls) != 1 {
			t.Fatalf("got %d listeners, err %v", len(ls), err)
		}
		if os.Getenv("LISTEN_FDS") != "" {
			t.Error("LISTEN_FDS not unset")
		}
		c, err := ls[0].Accept()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte("hi"))
		_ = c.Close()
		return
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	f, err := l.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSystemdListeners$")
	cmd.Env = append(os.Environ(), "ET_TEST_ACTIVATION_CHILD=1", "LISTEN_FDS=1")
	cmd.ExtraFiles = []*os.File{f}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	_ = l.Close()

	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	_, _ = c.Read(buf)
	_ = c.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, out.String())
	}
	if string(buf) != "hi" {
		t.Errorf("read %q from activated listener", buf)
	}
}

func TestSystemdListenersNotActivated(t *testing.T) {
	t.Setenv("LISTEN_PID", "1")
	t.Setenv("LISTEN_FDS", "1")
	if ls, err := systemdListeners(); ls != nil || err != nil {
		t.Errorf("other process's LISTEN_PID: got %v, %v", ls, err)
	}
}
