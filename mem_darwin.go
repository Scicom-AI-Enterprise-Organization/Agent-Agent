package main

import (
	"encoding/binary"
	"syscall"
)

// memTotal: this computer's memory in bytes.
func memTotal() int64 {
	s, err := syscall.Sysctl("hw.memsize") // a number, which Sysctl returns as raw bytes without the last zero
	if err != nil {
		return 0
	}
	b := make([]byte, 8)
	copy(b, s)
	return int64(binary.LittleEndian.Uint64(b))
}

// memPressure: the system's own word on it (1 fine, 2 short, 4 critical), and how much is free, in percent.
func memPressure() (level, free int) {
	l, err := syscall.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return 1, 100
	}
	f, err := syscall.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		f = 100
	}
	return int(l), int(f)
}
