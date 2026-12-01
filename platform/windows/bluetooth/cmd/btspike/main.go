//go:build windows && btspike

// Command btspike runs one item of the Windows Bluetooth spike without any Go
// test flag. Every subcommand maps onto the same function that the tagged Go
// test calls, so both entry points measure the same code.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	winbluetooth "github.com/lebe-dev/unison/platform/windows/bluetooth"
)

// Exit codes of the command.
const (
	// exitOK reports a finished item.
	exitOK = 0
	// exitItem reports an item that failed to measure its gate.
	exitItem = 1
	// exitUsage reports a missing or unknown subcommand.
	exitUsage = 2
	// exitDisabled reports a run without BTSPIKE_HARDWARE=1.
	exitDisabled = 3
	// exitResult reports a result file that could not be written.
	exitResult = 4
)

// usage is printed for help and for a bad subcommand.
const usage = `btspike - Windows Bluetooth spike of T43

usage: btspike <item>
       btspike all
       btspike diag
       btspike diagstep <step>

steps of diagstep, each runs alone:
  apartment         start the apartment and report RoInitialize
  factory           activation and QueryInterface matrix of the adapter
  async             start GetDefaultAsync and watch its status
  probe             activation, operation and the completion handler probe
  eventprobe        register and remove a watcher event handler
  radio             the radios of the host

diagnostic:
  diag              the whole diagnostic, one line per step, nothing changed
  diagstep <step>   one step of it, for a run that has to be localized

  environment       OS build, adapter role flags, package identity
  advertise         start the GATT server and watch the advertisement
  packaging         provider, advertisement and watcher without package identity
  all               environment, advertise and packaging in order

items that need a peer:
  central           scan, five connects, 64 KiB both ways, three reconnects
                    peer: Pixel 11 Pro running the Android spike peripheral
  bulk              informational 1 MiB both ways
                    peer: Pixel 11 Pro running the Android spike peripheral
  peripheral-serve  Windows GATT server for a central peer
                    peer: fella-max running the T04 central
  adapter-cycle     reconnect after the owner switches the radio off and on
                    peer: Pixel 11 Pro; the owner is at the keyboard
  lock-screen       link survival across a workstation lock
                    peer: Pixel 11 Pro; the owner is at the keyboard

environment:
  BTSPIKE_HARDWARE=1      required for every item except diag
  BTSPIKE_RESULT_DIR      result directory, default t43-results
  BTSPIKE_WINDOW          notification window, default 2
  BTSPIKE_PEER_WAIT       peer wait, default 10m
  BTSPIKE_PAYLOAD         measured text size, default 64 KiB
  BTSPIKE_CYCLES          connect and reconnect cycles, default 5
  BTSPIKE_BULK            informational size, default 1 MiB

results:
  one file per item, <BTSPIKE_RESULT_DIR>\T43-<item>.json

exit codes:
  0  the item finished
  1  the item failed; the result file still holds the partial numbers
  2  bad usage
  3  BTSPIKE_HARDWARE is not 1
  4  the result file could not be written
  5  a diagnostic ABI step stalled; the output names the step

Run one item at a time and never two Bluetooth runs on the same radio.`

// main runs the command and ends the process with its exit code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one subcommand and returns its exit code.
func run(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, usage)
		return exitUsage
	}
	name := strings.ToLower(strings.TrimSpace(args[0]))
	switch name {
	case "help", "-h", "--help", "/?":
		_, _ = fmt.Fprintln(stdout, usage)
		return exitOK
	case "":
		_, _ = fmt.Fprintln(stderr, usage)
		return exitUsage
	case "all":
		return runAll(stdout, stderr)
	case "diag":
		return runDiag(stdout, stderr, "")
	case "diagstep":
		if len(args) != 2 {
			_, _ = fmt.Fprintf(stderr, "btspike: diagstep needs one word: %s\n", strings.Join(winbluetooth.DiagWords(), ", "))
			return exitUsage
		}
		return runDiag(stdout, stderr, strings.ToLower(strings.TrimSpace(args[1])))
	}
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, usage)
		return exitUsage
	}
	item, ok := winbluetooth.LookupItem(name)
	if !ok {
		_, _ = fmt.Fprintf(stderr, "btspike: unknown item %q\n\n%s\n", name, usage)
		return exitUsage
	}
	if os.Getenv("BTSPIKE_HARDWARE") != "1" {
		_, _ = fmt.Fprintln(stderr, "btspike: set BTSPIKE_HARDWARE=1 to run against the local adapter")
		return exitDisabled
	}
	if item.Peer != "none" {
		logf(stdout, "item %s needs %s; start the peer first", item.Name, item.Peer)
	}
	return execute(stdout, stderr, item.Name)
}

// runDiag prints the ABI steps of the adapter activation, or one of them when
// word is not empty. It changes nothing and reads no device data, so it needs
// no peer and no radio.
func runDiag(stdout, stderr *os.File, word string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	name := "diag"
	if word != "" {
		name = "diagstep " + word
	}
	logf(stdout, "running %s", name)
	report := func(format string, args ...any) { logf(stdout, format, args...) }
	var err error
	if word == "" {
		err = winbluetooth.RunDiag(ctx, report)
	} else {
		err = winbluetooth.RunDiagStep(ctx, word, report)
	}
	code := exitOK
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "btspike: %s failed: %v\n", name, err)
		code = exitItem
	}
	// The file keeps the exit code too, so a run that dies leaves a complete
	// record even when nobody sees the console.
	logf(stdout, "exit code: %d", code)
	winbluetooth.AppendDiagLine(word, fmt.Sprintf("exit code: %d", code))
	return code
}

// runAll runs the items that need no peer.
func runAll(stdout, stderr *os.File) int {
	if os.Getenv("BTSPIKE_HARDWARE") != "1" {
		_, _ = fmt.Fprintln(stderr, "btspike: set BTSPIKE_HARDWARE=1 to run against the local adapter")
		return exitDisabled
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	code := exitOK
	for _, item := range winbluetooth.Items() {
		if item.Peer != "none" {
			continue
		}
		if result := executeWith(ctx, stdout, stderr, item.Name); result != exitOK {
			code = result
		}
	}
	return code
}

// execute runs one item with a cancellable context.
func execute(stdout, stderr *os.File, name string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return executeWith(ctx, stdout, stderr, name)
}

// executeWith runs one item and reports its result file.
func executeWith(ctx context.Context, stdout, stderr *os.File, name string) int {
	logf(stdout, "running %s", name)
	path, err := winbluetooth.RunItem(ctx, name, func(format string, args ...any) {
		logf(stdout, format, args...)
	})
	if path != "" {
		logf(stdout, "wrote %s", path)
	}
	if err == nil {
		logf(stdout, "%s done", name)
		return exitOK
	}
	if path == "" {
		_, _ = fmt.Fprintf(stderr, "btspike: %s failed: %v\n", name, err)
		return exitResult
	}
	_, _ = fmt.Fprintf(stderr, "btspike: %s failed: %v\n", name, err)
	if errors.Is(err, winbluetooth.ErrUnknownItem) {
		return exitUsage
	}
	return exitItem
}

// logf writes one line of progress.
func logf(writer *os.File, format string, args ...any) {
	_, _ = fmt.Fprintf(writer, "btspike: "+format+"\n", args...)
}
