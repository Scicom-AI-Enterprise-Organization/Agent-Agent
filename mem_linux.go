package main

// The guard is for the user's own computer, where one program can take every session down.
func memTotal() int64                { return 0 }
func memPressure() (level, free int) { return 1, 100 }
