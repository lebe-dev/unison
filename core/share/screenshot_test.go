package share

import "testing"

func TestScreenshotPath(t *testing.T) {
	tests := map[string]bool{
		"/home/user/Pictures/Screenshots/2026-11-29.png": true,
		"/home/user/Desktop/Screenshot 2026-11-29.png":   true,
		"C:/Users/user/Pictures/photo.jpg":               false,
		"/home/user/notes/screenshot.txt":                false,
	}
	for path, want := range tests {
		if got := screenshotPath(path); got != want {
			t.Errorf("screenshotPath(%q) = %v, want %v", path, got, want)
		}
	}
}
