package share

import "testing"

func TestScreenshotPath(t *testing.T) {
	tests := []struct {
		path     string
		mimeType string
		want     bool
	}{
		{"/home/user/Pictures/Screenshots/2026-11-29.png", "image/png", true},
		{"/home/user/Desktop/Screenshot 2026-11-29.png", "image/png", true},
		{`C:\Users\user\Pictures\Screenshots\2026-11-29.png`, "image/png", true},
		{"/tmp/Screenshot_20261130", "image/png", true},
		{"C:/Users/user/Pictures/photo.jpg", "image/jpeg", false},
		{"/home/user/notes/screenshot.txt", "text/plain", false},
		{"/home/user/Pictures/Screenshots/2026-11-29.bin", "", false},
	}
	for _, tc := range tests {
		if got := screenshotPath(tc.path, tc.mimeType); got != tc.want {
			t.Errorf("screenshotPath(%q, %q) = %v, want %v", tc.path, tc.mimeType, got, tc.want)
		}
	}
}
