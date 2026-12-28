package model

import "testing"

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"bad\xffbyte": "badbyte",
		"abcdefghé":   "abcdefgh", // the cut would fall inside é
		"\x00":        "",
	} {
		if got := CleanText(in, 9); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := CleanText(" Home\x00 Circuit\n", 255); got != "Home Circuit" {
		t.Errorf("got %q", got)
	}
}
