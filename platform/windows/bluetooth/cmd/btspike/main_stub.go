//go:build !(windows && btspike)

// Command btspike runs one item of the Windows Bluetooth spike. This build of
// the command only reports how the real one is built, so that a cross-platform
// build of every package stays green.
package main

import (
	"fmt"
	"os"
)

// main reports the missing build condition.
func main() {
	fmt.Fprintln(os.Stderr, "btspike: build this command for Windows with the btspike tag")
	os.Exit(3)
}
