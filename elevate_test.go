package main

import (
	"reflect"
	"testing"
)

func TestFlagArgsRoundTrip(t *testing.T) {
	t.Setenv("MOUSEJIGGLER_HOME", t.TempDir())
	c, err := newConfig("Mon,Wed-Fri", []string{"08:05-12:05", "13:30-17:30"}, 90e9)
	if err != nil {
		t.Fatal(err)
	}
	args, res := extractResultFile(append(c.flagArgs(), "--result-file", `C:\x\r.txt`))
	if res != `C:\x\r.txt` {
		t.Fatalf("result file %q", res)
	}
	c2, err := parseConfig(args)
	if err != nil {
		t.Fatal(err)
	}
	if c2.days != c.days || !reflect.DeepEqual(c2.windows, c.windows) || c2.interval != c.interval {
		t.Fatalf("round trip: %+v vs %+v", c2, c)
	}
}
