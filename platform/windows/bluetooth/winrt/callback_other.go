//go:build !windows

package winrt

// callbackRegistry owns no callback objects without COM.
type callbackRegistry struct{}

// closeAll has nothing to release.
func (c *callbackRegistry) closeAll() error { return nil }
