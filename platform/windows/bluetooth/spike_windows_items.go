//go:build windows && btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Item is one gate item of the spike. The name is the subcommand of the
// command front end, the suffix of the result file and the Go test name.
type Item struct {
	// Name identifies the item.
	Name string
	// Budget bounds one run of the item.
	Budget time.Duration
	// Peer names the peer that the item needs, or none.
	Peer string
}

// itemRun measures one gate item.
type itemRun func(context.Context, options, func(string, ...any)) (document, error)

// items returns the gate items in the order of the runbook.
func items() []Item {
	return []Item{
		{Name: "environment", Budget: time.Minute, Peer: "none"},
		{Name: "advertise", Budget: 2 * time.Minute, Peer: "none"},
		{Name: "packaging", Budget: 3 * time.Minute, Peer: "none"},
		{Name: "central", Budget: 20 * time.Minute, Peer: "peer-1 peripheral"},
		{Name: "bulk", Budget: 40 * time.Minute, Peer: "peer-1 peripheral"},
		{Name: "peripheral-serve", Budget: 40 * time.Minute, Peer: "peer-1 central"},
		{Name: "adapter-cycle", Budget: 20 * time.Minute, Peer: "peer-1 peripheral"},
		{Name: "lock-screen", Budget: 20 * time.Minute, Peer: "peer-1 peripheral"},
	}
}

// runners maps every item to its measurement.
var runners = map[string]itemRun{
	"environment":      runEnvironment,
	"advertise":        runAdvertise,
	"packaging":        runPackaging,
	"central":          runCentral,
	"bulk":             runBulk,
	"peripheral-serve": runPeripheralServe,
	"adapter-cycle":    runAdapterCycle,
	"lock-screen":      runLockScreen,
}

// Items returns the gate items in run order.
func Items() []Item { return items() }

// LookupItem returns the item with the given name.
func LookupItem(name string) (Item, bool) {
	for _, item := range items() {
		if item.Name == name {
			return item, true
		}
	}
	return Item{}, false
}

// RunItem runs one gate item with the options of the environment, writes its
// result file and returns the path. A failed item still writes the file, so a
// partial run keeps the numbers that the host produced.
func RunItem(parent context.Context, name string, logf func(string, ...any)) (string, error) {
	item, ok := LookupItem(name)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownItem, name)
	}
	run, ok := runners[name]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownItem, name)
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	ctx, cancel := context.WithTimeout(parent, item.Budget)
	defer cancel()

	opts := loadOptions()
	doc, runErr := run(ctx, opts, logf)
	path, writeErr := writeDocument(opts.resultDir, "T43-"+item.Name+".json", doc)
	switch {
	case writeErr != nil && runErr != nil:
		return path, errors.Join(writeErr, runErr)
	case writeErr != nil:
		return path, writeErr
	default:
		return path, runErr
	}
}

// RunAll runs the items that need no peer, in order. A peer item cannot run
// here, because it needs a peer run between the start and the end of the item.
func RunAll(parent context.Context, logf func(string, ...any)) ([]string, error) {
	paths := make([]string, 0, len(items()))
	var failures []error
	for _, item := range items() {
		if item.Peer != "none" {
			continue
		}
		path, err := RunItem(parent, item.Name, logf)
		if path != "" {
			paths = append(paths, path)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", item.Name, err))
		}
	}
	return paths, errors.Join(failures...)
}

// ErrUnknownItem reports a subcommand that names no item.
var ErrUnknownItem = ErrSpike("windows/bluetooth: unknown item")
