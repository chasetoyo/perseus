package handler

import "testing"

func TestIsHTTPURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		raw  string
		want bool
	}{
		{"https://storage.example.com/photos/a.jpg", true},
		{"http://10.0.2.2:9199/photo.jpg", true},
		{"javascript:alert(1)", false},
		{"data:image/png;base64,AAAA", false},
		{"file:///etc/passwd", false},
		{"ftp://example.com/a.jpg", false},
		{"https:///no-host", false},
		{"//example.com/a.jpg", false},
		{"not a url", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := isHTTPURL(tc.raw); got != tc.want {
			t.Errorf("isHTTPURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
