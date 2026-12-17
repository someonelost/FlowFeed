package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMaintenanceCLIRejectsUnsafeBoundsWithoutDatabase(t *testing.T) {
	for _, args := range [][]string{
		{"-unknown-media-stats", "-apply"}, {"-unknown-media-stats", "-retired-media"},
		{"-retain", "24h"}, {"-batch", "0"}, {"-batch", "1001"}, {"-batches", "0"}, {"-batches", "101"}, {"-timeout", "0"}, {"-timeout", "31m"}, {"unexpected"}, {"-unknown"}, {"-inbox-stats", "-apply"}, {"-inbox-stats", "-retired-media"}, {"-retired-media", "-retain", "167h"}, {"-retired-media", "-import-media"},
	} {
		var out, stderr bytes.Buffer
		if err := run(args, &out, &stderr); err == nil || out.Len() != 0 {
			t.Fatalf("unsafe args %v: %v %s", args, err, out.String())
		}
	}
}

func TestMaintenanceCLIHelpDoesNotContactDatabase(t *testing.T) {
	var out, stderr bytes.Buffer
	if err := run([]string{"-help"}, &out, &stderr); err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), "-apply") {
		t.Fatalf("help failed: %v %s", err, stderr.String())
	}
}
