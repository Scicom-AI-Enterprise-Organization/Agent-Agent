package main

import (
	"os"
	"syscall"
)

// punchHole gives back the disk blocks of a range that is to read as zeros. Off and n are whole blocks.
func punchHole(f *os.File, off, n int64) error {
	if n <= 0 {
		return nil
	}
	return syscall.Fallocate(int(f.Fd()), 0x1|0x2, off, n) // keep the length, punch a hole
}
