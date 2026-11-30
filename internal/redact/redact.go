// Package redact removes the personal data that must not leave the device.
package redact

import "regexp"

// pathPattern matches absolute paths of common system directories and Windows
// drive paths. The first token has no spaces; a following token continues the
// path only while it carries a separator, so prose after a path stays. The
// leading character is kept, so a path inside a URL is not touched when no
// separator precedes it.
var pathPattern = regexp.MustCompile(
	`(?i)(^|[\s"'(<]|\[)((?:/(?:Users|home|root|tmp|private|var|opt|mnt|data|storage)/|[A-Za-z]:[\\/])[^\s"'<>|:)\]},;]*(?:[ \t]+[^\s"'<>|:)\]},;]*[\\/][^\s"'<>|:)\]},;]*)*)`,
)

// identifierPatterns replace the hardware and protocol identifiers that a log
// or a diagnostic export must not carry. The order matters: a MAC address and a
// UUID are matched before the generic hexadecimal runs, so their placeholder
// names the shape that was found.
var identifierPatterns = []struct {
	pattern *regexp.Regexp
	replace string
}{
	// A certificate fingerprint with separated bytes.
	{regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){15,}[0-9a-f]{2}\b`), "[fingerprint]"},
	// A MAC address with its usual separators.
	{regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`), "[mac]"},
	// An operating system device UUID in its canonical form.
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`), "[uuid]"},
	// A backend label of a peer, link or platform handle.
	{regexp.MustCompile(`(?i)\b(?:peer|central|peripheral|candidate|handle|gatt|link|device|ble)-[0-9a-z]{1,32}\b`), "[handle]"},
	// A hexadecimal byte dump.
	{regexp.MustCompile(`(?i)\b0x[0-9a-f]{2,}\b`), "[bytes]"},
	// A long hexadecimal run: a discovery tag, a pairing locator, a certificate
	// fingerprint or a payload digest.
	{regexp.MustCompile(`(?i)\b[0-9a-f]{16,}\b`), "[bytes]"},
	// A padded base64 payload.
	{regexp.MustCompile(`\b[A-Za-z0-9+/]{32,}={1,2}`), "[bytes]"},
}

// Paths replaces the absolute paths of a text with "[path]".
func Paths(text string) string {
	return pathPattern.ReplaceAllString(text, "${1}[path]")
}

// Identifiers replaces the hardware and protocol identifiers of a text with a
// placeholder of their shape.
func Identifiers(text string) string {
	for _, rule := range identifierPatterns {
		text = rule.pattern.ReplaceAllString(text, rule.replace)
	}
	return text
}

// Text replaces the absolute paths and the identifiers of a text. It is the
// form every log line and diagnostic export uses.
func Text(text string) string {
	return Identifiers(Paths(text))
}
