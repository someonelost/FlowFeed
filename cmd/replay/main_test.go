package main

import (
	"flag"
	"testing"
)

func TestReplayRejectsUnknownCommandsBeforeBrokerAccess(t *testing.T) {
	for _, args := range [][]string{{"outobx", "-id", "event", "-target", "rabbit"}, {"-n", "2", "extra"}, {"--", "outbox"}, {"-n", "0"}, {"-n", "101"}} {
		if n, err := deadLimit(args); err == nil || n != 0 {
			t.Errorf("unexpected replay: %q -> %d %v", args, n, err)
		}
	}
	if n, err := deadLimit(nil); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := deadLimit([]string{"-n", "100"}); err != nil || n != 100 {
		t.Fatal(n, err)
	}
	if _, err := deadLimit([]string{"-help"}); err != flag.ErrHelp {
		t.Fatal(err)
	}
}
