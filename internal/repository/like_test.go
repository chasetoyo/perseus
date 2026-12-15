package repository

import "testing"

func TestContainsPattern(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in, want string
	}{
		{"laguna", "%laguna%"},
		{"100%", `%100\%%`},
		{"a_b", `%a\_b%`},
		{`back\slash`, `%back\\slash%`},
		{"%", `%\%%`},
		{"_%\\", `%\_\%\\%`},
		{"", "%%"},
	}
	for _, tc := range tests {
		if got := containsPattern(tc.in); got != tc.want {
			t.Errorf("containsPattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
