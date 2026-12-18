package chunks

import "testing"

func TestCanonicalDimension(t *testing.T) {
	for in, want := range map[string]string{
		"overworld": "overworld", "0": "overworld",
		"nether": "nether", "-1": "nether",
		"end": "end", "1": "end",
	} {
		if got, ok := CanonicalDimension(in); !ok || got != want {
			t.Errorf("CanonicalDimension(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "all", "moon", "the_nether", "2"} {
		if got, ok := CanonicalDimension(in); ok {
			t.Errorf("CanonicalDimension(%q) = %q, true; want false", in, got)
		}
	}
}
