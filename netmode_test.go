package main

import "testing"

func TestWifiAllowed(t *testing.T) {
	cases := []struct {
		mode  string
		cable bool
		want  bool
	}{
		{"", false, true}, {"", true, false}, {"auto", true, false},
		{"cable", false, false}, {"both", true, true},
	}
	for _, c := range cases {
		if got := (&Tools{NetMode: c.mode}).wifiAllowed(c.cable); got != c.want {
			t.Errorf("mode=%q cable=%v: got %v", c.mode, c.cable, got)
		}
	}
}
