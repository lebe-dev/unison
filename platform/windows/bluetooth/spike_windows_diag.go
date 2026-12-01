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
	// exitStall is the process exit code of a stalled ABI step. The call
	// cannot be interrupted, so the diagnostic writes the evidence and ends.
	exitStall = 5
)

// RunDiag prints the ABI steps of the adapter activation, the production role
// flag path with a trace of every asynchronous call, and the radios of the
// host. Every line is written to the console and to T43-diag.txt as soon as the
// step finished, and the run always ends with a verdict line.
func RunDiag(parent context.Context, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	file, path, err := openDiagLog(loadOptions().resultDir)
	if err != nil {
		logf("diag log: %v", err)
	}
	if file != nil {
		defer func() { _ = file.Close() }()
		logf("diag log %s", path)
	}
	emit := func(line string) {
		logf("%s", line)
		if file == nil {
			return
		}
		_, _ = file.WriteString(line + "\n")
		_ = file.Sync()
	}

	// The verdict is emitted last, whatever path the run took, including a
	// timeout that stopped a branch.
	first := "none"
	defer func() { emit("verdict first failure: " + first) }()

	ctx, cancel := context.WithTimeout(parent, diagBudget)
	defer cancel()

	emit(fmt.Sprintf("abi goos=%s goarch=%s packaged=%v",
		runtime.GOOS, runtime.GOARCH, currentPackageIdentity()))

	rt, err := winrt.New()
	if err != nil {
		emit("apartment failed: " + err.Error())
		first = "RoInitialize: " + err.Error()
		return err
	}
	defer func() { _ = rt.Close() }()
	rt.SetTrace(func(line string) { emit("trace " + line) })
	defer rt.SetTrace(nil)

	completionIID, completionErr := winrt.ParameterizedIID([]string{
		"Windows.Foundation.IAsyncOperationCompletedHandler`1",
		"Windows.Devices.Bluetooth.BluetoothAdapter",
	})
	if completionErr != nil {
		emit("expected completion delegate iid: " + completionErr.Error())
	} else {
		emit("expected completion delegate iid " + completionIID.String())
	}

	eventIID, eventIIDErr := winrt.ParameterizedIID([]string{
		"Windows.Foundation.TypedEventHandler`2",
		"Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher",
		"Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementReceivedEventArgs",
	})
	if eventIIDErr != nil {
		emit("expected event delegate iid: " + eventIIDErr.Error())
	} else {
		emit("expected event delegate iid " + eventIID.String())
	}

	var expected *winrt.GUID
	if completionErr == nil {
		expected = &completionIID
	}
	inspectVerdict := rt.Inspect(winrt.InspectRequest{
		Class:   "Windows.Devices.Bluetooth.BluetoothAdapter",
		Statics: iidBluetoothAdapterStatics,
		Probes: []winrt.InspectProbe{
			{Name: "IUnknown", IID: iidIUnknown},
			{Name: "IActivationFactory", IID: iidIActivationFactory},
			{Name: "IBluetoothAdapterStatics", IID: iidBluetoothAdapterStatics},
		},
		Method:     slotAdapterStaticsGetDefault,
		MethodName: "GetDefaultAsync",
		ResultProbes: []winrt.InspectProbe{
			{Name: "IUnknown", IID: iidIUnknown},
			{Name: "IInspectable", IID: winrt.IInspectable()},
			{Name: "IBluetoothAdapter", IID: iidBluetoothAdapter},
			{Name: "IBluetoothAdapter3", IID: iidBluetoothAdapter3},
		},
		Control:          &winrt.InspectMethod{Name: "GetDeviceSelector", Slot: slotAdapterStaticsSelector, Text: true},
		ProbeCompletion:  true,
		ExpectedDelegate: expected,
		Stall: func(label string, slot int) {
			emit(fmt.Sprintf("STALL at %s slot=%d after %s", label, slot, winrt.StallLimit))
			emit("verdict first failure: stall at " + label)
			os.Exit(exitStall)
		},
	}, emit)
	if inspectVerdict != "none" {
		first = inspectVerdict
	}

	// The production path runs whatever the raw steps reported, because its
	// trace is the comparison that the raw steps cannot give.
	flags, rolesErr := readRoleFlags(ctx, rt)
	if rolesErr != nil {
		emit("roles failed: " + rolesErr.Error())
	} else {
		emit(fmt.Sprintf("roles low_energy=%v central=%v peripheral=%v classic=%v offload=%v extended=%v max_advertisement=%d radio=%s %s",
			flags.LowEnergy, flags.Central, flags.Peripheral, flags.Classic,
			flags.AdvertisementOffload, flags.ExtendedAdvertisement, flags.MaxAdvertisementBytes,
			flags.RadioKind, flags.RadioState))
	}

	eventErr := runEventProbe(ctx, rt, emit)
	if eventErr != nil {
		emit("event probe failed: " + eventErr.Error())
	}

	radioErr := runRadioDiag(ctx, rt, emit)
	if radioErr != nil {
		emit("radios failed: " + radioErr.Error())
	}

	switch {
	case first == "none" && rolesErr != nil:
		first = "roles: " + rolesErr.Error()
	case first == "none" && radioErr != nil:
		first = "radios: " + radioErr.Error()
	}
	if eventErr != nil && first == "none" {
		first = "event probe: " + eventErr.Error()
	}
	if first != "none" || rolesErr != nil || radioErr != nil {
		return ErrSpike("the adapter activation failed; see the verdict line")
	}
	return nil
}

// runEventProbe registers and removes an event handler, which shows whether an
// event source asks for the delegate identifier of a TypedEventHandler.
func runEventProbe(_ context.Context, rt *winrt.Runtime, emit func(string)) error {
	watcher, err := instance(rt, "Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher", iidAdvertisementWatcher)
	if err != nil {
		return err
	}
	defer closeObject(watcher)

	rt.ResetCallbackQueries()
	handle, err := watcher.Subscribe(
		winrt.Event{Add: slotWatcherReceived, Remove: slotWatcherRemoveReceied},
		func(_, _ winrt.Object) {})
	code := hresultOf(err)
	emit(fmt.Sprintf("event probe add_Received hr=0x%08x", uint32(code)))
	for _, answer := range rt.CallbackQueries() {
		result := "no"
		if answer.OK {
			result = "ok"
		}
		emit(fmt.Sprintf("event probe callback QI %s -> %s", answer.IID.String(), result))
	}
	if err != nil {
		return err
	}
	releaseErr := handle.Release()
	emit(fmt.Sprintf("event probe remove_Received hr=0x%08x", uint32(hresultOf(releaseErr))))
	return releaseErr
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

// runRadioDiag reports the radios of the host. The radio name is never read;
// each radio appears as radio-N.
func runRadioDiag(ctx context.Context, rt *winrt.Runtime, emit func(string)) error {
	statics, err := activate(rt, "Windows.Devices.Radios.Radio", iidRadioStatics)
	if err != nil {
		return err
	}
	defer closeObject(statics)

	operation, err := invokeObject(statics, slotRadioStaticsGetRadios, iidVectorView)
	if err != nil {
		return err
	}
	radios, err := awaitObject(ctx, operation, iidVectorView)
	if err != nil {
		return err
	}
	defer closeObject(radios)

	count, err := vectorLen(radios)
	if err != nil {
		return err
	}
	if count == 0 {
		emit("radio none")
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
			emit(fmt.Sprintf("radio %s unreadable", label))
		} else {
			emit(fmt.Sprintf("radio %s kind=%s state=%s name=<redacted>",
				label, radioKindText(kind), radioStateText(state)))
		}
		closeObject(radio)
	}
	return nil
}

// openDiagLog opens the diagnostic log next to the other results.
func openDiagLog(dir string) (*os.File, string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, "T43-diag.txt")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // The path is chosen by the caller.
	if err != nil {
		return nil, path, err
	}
	return file, path, nil
}
