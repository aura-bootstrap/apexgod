package channel

import "testing"

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		raw string
		id  ID
	}{
		{"user", User}, {" DEV ", Dev}, {"Admin", Admin},
	} {
		spec, err := Parse(tc.raw)
		if err != nil || spec.ID != tc.id {
			t.Fatalf("Parse(%q) = %+v, %v", tc.raw, spec, err)
		}
	}
	for _, raw := range []string{"", "internal", "USER2"} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("Parse(%q) accepted", raw)
		}
	}
}