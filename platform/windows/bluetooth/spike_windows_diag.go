//go:build windows && btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Interface identifiers that the diagnostic requests. They come from the
// Windows metadata; the identifiers of the spike interfaces are in
// spike_windows_winrt.go.
var (
	iidIUnknown           = mustGUID("00000000-0000-0000-c000-000000000046")
	iidIActivationFactory = mustGUID("00000035-0000-0000-c000-000000000046")
)

// Limits of the diagnostic.
const (
	// diagBudget bounds the whole diagnostic, including the waits on operations.
	diagBudget = 3 * time.Minute
	// exitStall is the process exit code of a stalled step. A step that does
	// not return cannot be interrupted, so the diagnostic writes the evidence
	// and ends the process.
	exitStall = 5
)

// DiagWords returns the single steps that diagstep accepts, in run order.
func DiagWords() []string {
	return []string{"apartment", "factory", "async", "probe", "eventprobe", "radio"}
}

// RunDiag runs the whole diagnostic: the activation, the completion probe, the
// delegate identifiers, the event probe and the radios.
func RunDiag(ctx context.Context, logf func(string, ...any)) error {
	return runDiag(ctx, logf, "")
}

// RunDiagStep runs one step of the diagnostic. It exists so that a stall can be
// localized with several short runs instead of one long one.
func RunDiagStep(ctx context.Context, word string, logf func(string, ...any)) error {
	for _, known := range DiagWords() {
		if known == word {
			return runDiag(ctx, logf, word)
		}
	}
	return fmt.Errorf("%w: %s", ErrUnknownItem, word)
}

// diagnostic holds one run of the diagnostic.
type diagnostic struct {
	ctx   context.Context
	emit  func(string)
	file  *os.File
	rt    *winrt.Runtime
	only  string
	first string
}

// runDiag runs the whole diagnostic or one step of it.
func runDiag(parent context.Context, logf func(string, ...any), only string) (err error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	d := &diagnostic{only: only, first: "none"}
	d.openLog(loadOptions().resultDir, diagLogName(only), logf)
	defer d.closeLog()
	// The verdict is the last line of every run, including a step that failed
	// or a probe that never completed. The recover below runs first, so the
	// verdict still carries the reason of an aborted run.
	defer func() { d.emit("verdict first failure: " + d.first) }()
	defer func() {
		if recovered := recover(); recovered != nil {
			d.emit(fmt.Sprintf("failed: panic: %v", recovered))
			d.setFirst(fmt.Sprintf("panic: %v", recovered))
			err = ErrSpike("the diagnostic aborted; see the failed line")
		}
	}()

	ctx, cancel := context.WithTimeout(parent, diagBudget)
	defer cancel()
	d.ctx = ctx

	d.emit("start")
	d.emit(fmt.Sprintf("abi goos=%s goarch=%s packaged=%v",
		runtime.GOOS, runtime.GOARCH, currentPackageIdentity()))

	if err := d.within("apartment: winrt.New", d.openRuntime); err != nil {
		d.emit("apartment failed: " + err.Error())
		d.setFirst("apartment: " + err.Error())
		return err
	}
	defer d.closeRuntime()
	apartment, code := d.rt.Apartment()
	d.emit(fmt.Sprintf("apartment %s, RoInitialize hr=0x%08x", apartment, uint32(code)))

	switch only {
	case "apartment":
		return d.result()
	case "factory":
		return d.within("factory", d.factory)
	case "async":
		return d.async()
	case "probe":
		return d.probe()
	case "eventprobe":
		return d.within("eventprobe", d.eventProbe)
	case "radio":
		return d.within("radio", d.radio)
	}

	// The raw activation and the completion probe come first, because they are
	// the decisive measurement. The official delegate identifiers follow, are
	// bounded, and never abort the run.
	// The probe is not stage-armed: its status wait is a measured 30 s. Every
	// call inside it is armed on its own.
	if err := d.probe(); err != nil {
		d.emit("probe failed: " + err.Error())
	}
	if err := d.within("eventprobe", d.eventProbe); err != nil {
		d.emit("event probe failed: " + err.Error())
	}
	if err := d.within("radio", d.radio); err != nil {
		d.emit("radio failed: " + err.Error())
	}
	return d.result()
}

// result reports whether the run recorded a failure.
func (d *diagnostic) result() error {
	if d.first != "none" {
		return ErrSpike("the diagnostic recorded a failure; see the verdict line")
	}
	return nil
}

// setFirst remembers the first failure of the run.
func (d *diagnostic) setFirst(value string) {
	if d.first == "none" && value != "" {
		d.first = value
	}
}

// openLog opens the diagnostic log and starts the emitter. Every line reaches
// the console and the file, and the file is synced before the next step runs,
// so a process that dies keeps the record of the steps that finished.
func (d *diagnostic) openLog(dir, name string, logf func(string, ...any)) {
	file, path, err := openDiagLog(dir, name)
	if err != nil {
		d.emit = func(line string) { logf("%s", line) }
		logf("diag log: %v", err)
		return
	}
	d.file = file
	d.emit = func(line string) {
		logf("%s", line)
		_, _ = file.WriteString(line + "\n")
		_ = file.Sync()
	}
	d.emit("diag log " + path)
}

// closeLog closes the log file.
func (d *diagnostic) closeLog() {
	if d.file != nil {
		_ = d.file.Close()
	}
}

// within runs one step under the stall watchdog. The step is either one ABI
// call or a group that has to finish before the run can mean anything.
func (d *diagnostic) within(label string, step func() error) error {
	timer := time.AfterFunc(winrt.StallLimit, func() { d.stall(label) })
	defer timer.Stop()
	return step()
}

// stall writes the evidence of one step that never returned and ends the run.
func (d *diagnostic) stall(label string) {
	d.emit(fmt.Sprintf("STALL at %s after %s", label, winrt.StallLimit))
	d.emit("verdict first failure: stall at " + label)
	os.Exit(exitStall)
}

// openRuntime starts the WinRT apartment.
func (d *diagnostic) openRuntime() error {
	rt, err := winrt.New()
	if err != nil {
		return err
	}
	d.rt = rt
	return nil
}

// closeRuntime closes the WinRT apartment.
func (d *diagnostic) closeRuntime() {
	if d.rt != nil {
		_ = d.rt.Close()
	}
}

// factory runs the activation and the QueryInterface matrix only.
func (d *diagnostic) factory() error {
	d.emit("step factory: activating the adapter statics")
	verdict := d.rt.Inspect(d.request(false, false), d.emit)
	return d.record("factory", verdict)
}

// async runs the production role-flag path with the runtime trace on, which
// prints a line before and after every asynchronous call it makes.
func (d *diagnostic) async() error {
	d.emit("step async: production role flags with trace")
	d.rt.SetTrace(func(line string) { d.emit("trace " + line) })
	defer d.rt.SetTrace(nil)

	flags, err := readRoleFlags(d.ctx, d.rt)
	if err != nil {
		d.emit("async failed: " + err.Error())
		d.setFirst("async: " + err.Error())
		return err
	}
	d.emit(fmt.Sprintf("roles low_energy=%v central=%v peripheral=%v classic=%v offload=%v extended=%v max_advertisement=%d radio=%s %s",
		flags.LowEnergy, flags.Central, flags.Peripheral, flags.Classic,
		flags.AdvertisementOffload, flags.ExtendedAdvertisement, flags.MaxAdvertisementBytes,
		flags.RadioKind, flags.RadioState))
	return nil
}

// probe runs the activation, the operation and the completion handler probe.
func (d *diagnostic) probe() error {
	d.emit("step probe: activating the adapter statics")
	verdict := d.rt.Inspect(d.request(true, true), d.emit)
	return d.record("probe", verdict)
}

// record stores the verdict of one inspection.
func (d *diagnostic) record(step, verdict string) error {
	if verdict == "none" {
		return nil
	}
	d.setFirst(step + ": " + verdict)
	return ErrSpike(verdict)
}

// request returns the inspection of the adapter. The method flag adds the
// GetDefaultAsync call, the probe flag adds the completion handler.
func (d *diagnostic) request(probe, method bool) winrt.InspectRequest {
	slot := uint16(0)
	if method {
		slot = slotAdapterStaticsGetDefault
	}
	return winrt.InspectRequest{
		Class:   "Windows.Devices.Bluetooth.BluetoothAdapter",
		Statics: iidBluetoothAdapterStatics,
		Probes: []winrt.InspectProbe{
			{Name: "IUnknown", IID: iidIUnknown},
			{Name: "IActivationFactory", IID: iidIActivationFactory},
			{Name: "IBluetoothAdapterStatics", IID: iidBluetoothAdapterStatics},
		},
		Method:     slot,
		MethodName: "GetDefaultAsync",
		ResultProbes: []winrt.InspectProbe{
			{Name: "IUnknown", IID: iidIUnknown},
			{Name: "IInspectable", IID: winrt.IInspectable()},
			{Name: "IBluetoothAdapter", IID: iidBluetoothAdapter},
			{Name: "IBluetoothAdapter3", IID: iidBluetoothAdapter3},
		},
		Control:         &winrt.InspectMethod{Name: "GetDeviceSelector", Slot: slotAdapterStaticsSelector, Text: true},
		ProbeCompletion: probe,
		Stall: func(label string, slot int) {
			d.stall(fmt.Sprintf("%s slot=%d", label, slot))
		},
	}
}

// eventProbe registers and removes an event handler, which shows whether an
// event source asks for the delegate identifier of a TypedEventHandler.
func (d *diagnostic) eventProbe() error {
	d.emit("step eventprobe: activating the watcher")
	watcher, err := instance(d.rt, "Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher", iidAdvertisementWatcher)
	if err != nil {
		d.setFirst("eventprobe: " + err.Error())
		return err
	}
	defer closeObject(watcher)

	d.rt.ResetCallbackQueries()
	handle, err := watcher.Subscribe(
		winrt.Event{Add: slotWatcherReceived, Remove: slotWatcherRemoveReceied},
		func(_, _ winrt.Object) {})
	code := hresultOf(err)
	d.emit(fmt.Sprintf("event probe add_Received hr=0x%08x", uint32(code)))
	d.queries("event probe")
	if err != nil {
		d.setFirst("eventprobe: add_Received hr=0x" + fmt.Sprintf("%08x", uint32(code)))
		return err
	}
	releaseErr := handle.Release()
	d.emit(fmt.Sprintf("event probe remove_Received hr=0x%08x", uint32(hresultOf(releaseErr))))
	if releaseErr != nil {
		d.setFirst("eventprobe: remove_Received failed")
	}
	return releaseErr
}

// queries prints the recorded QueryInterface answers of the last step.
func (d *diagnostic) queries(prefix string) {
	for _, entry := range d.rt.CallbackQueries() {
		result := "no"
		if entry.OK {
			result = "ok"
		}
		d.emit(fmt.Sprintf("%s callback QI %s -> %s", prefix, entry.IID.String(), result))
	}
}

// radio reports the radios of the host. The radio name is never read; each
// radio appears as radio-N.
func (d *diagnostic) radio() error {
	d.emit("step radio: activating the radio statics")
	statics, err := activate(d.rt, "Windows.Devices.Radios.Radio", iidRadioStatics)
	if err != nil {
		d.setFirst("radio: " + err.Error())
		return err
	}
	defer closeObject(statics)

	operation, err := invokeObject(statics, slotRadioStaticsGetRadios, iidVectorView)
	if err != nil {
		d.setFirst("radio: " + err.Error())
		return err
	}
	radios, err := awaitObject(d.ctx, operation, iidVectorView)
	if err != nil {
		d.emit("radio: GetRadiosAsync failed: " + err.Error())
		d.setFirst("radio: " + err.Error())
		return err
	}
	defer closeObject(radios)

	count, err := vectorLen(radios)
	if err != nil {
		d.setFirst("radio: " + err.Error())
		return err
	}
	if count == 0 {
		d.emit("radio none")
		return nil
	}
	for index := range count {
		radio, radioErr := vectorObject(radios, index, iidRadio)
		if radioErr != nil {
			continue
		}
		kind, kindErr := propInt32(radio, slotRadioKind)
		state, stateErr := propInt32(radio, slotRadioState)
		label := fmt.Sprintf("radio-%d", index+1)
		if kindErr != nil || stateErr != nil {
			d.emit(fmt.Sprintf("radio %s unreadable", label))
		} else {
			d.emit(fmt.Sprintf("radio %s kind=%s state=%s name=<redacted>",
				label, radioKindText(kind), radioStateText(state)))
		}
		closeObject(radio)
	}
	return nil
}

// diagLogName returns the log of one run: the combined log for the whole
// diagnostic and one file per step, so a later word never erases the evidence
// of an earlier one.
func diagLogName(only string) string {
	if only == "" {
		return "T43-diag.txt"
	}
	return "T43-diag-" + only + ".txt"
}

// AppendDiagLine appends one final line to the diagnostic log. The command uses
// it for the exit code, so a short file never ends without one. It appends
// instead of truncating, which would erase the run.
func AppendDiagLine(word, line string) {
	dir := loadOptions().resultDir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	path := filepath.Join(dir, diagLogName(word))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // The path is chosen by the caller.
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.WriteString(line + "\n")
	_ = file.Sync()
}

// hresultOf returns the result code that an error carried.
func hresultOf(err error) winrt.HResult {
	if err == nil {
		return 0
	}
	var code winrt.HResult
	if errors.As(err, &code) {
		return code
	}
	return 0
}

// openDiagLog opens the diagnostic log next to the other results.
func openDiagLog(dir, name string) (*os.File, string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // The path is chosen by the caller.
	if err != nil {
		return nil, path, err
	}
	return file, path, nil
}
