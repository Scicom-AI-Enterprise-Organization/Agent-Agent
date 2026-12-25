package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAccountsWhenThePageIsLeft(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cswap"), []byte("#!/bin/sh\nsleep 0.3\necho '{\"accounts\":[]}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	defer func() { accts.at, accts.body, accts.err = time.Time{}, nil, "" }()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if body, _, err := accounts(ctx, true); err != nil || string(body) != "{\"accounts\":[]}\n" {
		t.Errorf("the request was dropped while cswap ran: %q, %v", body, err)
	}
}
