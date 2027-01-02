package main

import (
	"strings"
	"testing"
)

func TestNewest(t *testing.T) {
	if got := newest("one\ntwo", 4000); got != "one\ntwo" {
		t.Errorf("a short note was changed: %q", got)
	}
	if got := newest("one\ntwo", 7); got != "one\ntwo" {
		t.Errorf("a note of just that length was cut: %q", got)
	}
	if got := newest("ut in half\nlast", 14); got != "…\nlast" {
		t.Errorf("got %q", got)
	}
	if got := newest(strings.Repeat("x", 20), 19); got != "…\n"+strings.Repeat("x", 20) {
		t.Errorf("a single long line was lost: %q", got)
	}
}
