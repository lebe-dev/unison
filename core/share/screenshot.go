package share

import (
	"path/filepath"
	"strings"
)

// screenshotPath reports common screenshot file and directory names. An
// explicit platform flag can still mark names that do not follow them.
func screenshotPath(path, mimeType string) bool {
	if !isImageMIME(mimeType) {
		return false
	}
	normalized := strings.ToLower(strings.ReplaceAll(filepath.ToSlash(path), "\\", "/"))
	for _, part := range strings.Split(normalized, "/") {
		if part == "screenshots" || part == "screenshot" {
			return true
		}
	}
	name := strings.TrimSuffix(filepath.Base(normalized), filepath.Ext(normalized))
	for _, prefix := range []string{
		"screenshot",
		"screen shot",
		"screen-shot",
		"screen_capture",
		"screen capture",
		"screencap",
		"скриншот",
		"снимок экрана",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
