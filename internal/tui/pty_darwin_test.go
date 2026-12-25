package tui

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const getTermios = unix.TIOCGETA

// openPTY returns a terminal's two ends.
func openPTY() (screen, tty *os.File, err error) {
	screen, err = os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	name := make([]byte, 128)
	for _, call := range []struct {
		request uintptr
		arg     unsafe.Pointer
	}{{unix.TIOCPTYGRANT, nil}, {unix.TIOCPTYUNLK, nil}, {unix.TIOCPTYGNAME, unsafe.Pointer(&name[0])}} {
		if _, _, code := unix.Syscall(unix.SYS_IOCTL, screen.Fd(), call.request, uintptr(call.arg)); code != 0 { //nolint:staticcheck // the only way without libc
			return nil, nil, code
		}
	}
	tty, err = os.OpenFile(string(name[:bytes.IndexByte(name, 0)]), os.O_RDWR|unix.O_NOCTTY, 0)
	return screen, tty, err
}
