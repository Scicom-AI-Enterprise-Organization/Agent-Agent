package main

import "testing"

func TestThrowaway(t *testing.T) {
	for dir, want := range map[string]bool{
		"/private/var/folders/zz/abc123/T/tmp1gr_7wwq": true,
		"/var/folders/zz/abc123/T/tmp1gr_7wwq":         true,
		"/tmp/tmp1gr_7wwq":                             true,
		"/tmp/clickproj":                               false,
		"/tmp/tmp1gr_7wwq/shop":                        false,
		"/var/folders/zz/abc123/T/agent-agent-it":      false,
		"/Users/alex/code/tmp1gr_7wwq":                 false,
		"/Users/alex/code/shop":                        false,
	} {
		if reThrowaway.MatchString(dir) != want {
			t.Errorf("%s: want %v", dir, want)
		}
	}
}
