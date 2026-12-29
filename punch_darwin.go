package main

import (
	"os"
	"syscall"
	"unsafe"
)

// punchHole gives back the disk blocks of a range that is to read as zeros. Off and n are whole blocks.
func punchHole(f *os.File, off, n int64) error {
	if n <= 0 {
		return nil
	}
	const fPunchhole = 99 // F_PUNCHHOLE in <sys/fcntl.h>
	h := struct {
		flags, reserved uint32
		off, n          int64
	}{off: off, n: n}
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), fPunchhole, uintptr(unsafe.Pointer(&h))); e != 0 {
		return e
	}
	return nil
}
