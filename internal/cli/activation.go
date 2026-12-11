package cli

import (
	"fmt"
	"net"
	"os"
	"strconv"
)

// listenFdsStart is SD_LISTEN_FDS_START, the first fd systemd passes.
const listenFdsStart = 3

// systemdListeners returns listeners passed via systemd socket activation
// (LISTEN_PID and LISTEN_FDS), or nil if not socket-activated. It unsets the
// activation environment variables so child processes do not inherit them.
func systemdListeners() ([]net.Listener, error) {
	pid, err := strconv.Atoi(os.Getenv("LISTEN_PID"))
	if err != nil || pid != os.Getpid() {
		return nil, nil
	}
	n, err := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	if err != nil || n <= 0 {
		return nil, nil
	}
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")

	var ls []net.Listener
	for fd := listenFdsStart; fd < listenFdsStart+n; fd++ {
		f := os.NewFile(uintptr(fd), "LISTEN_FD_"+strconv.Itoa(fd))
		l, err := net.FileListener(f)
		_ = f.Close()
		if err != nil {
			for _, open := range ls {
				_ = open.Close()
			}
			return nil, fmt.Errorf("socket activation fd %d: %w", fd, err)
		}
		ls = append(ls, l)
	}
	return ls, nil
}
