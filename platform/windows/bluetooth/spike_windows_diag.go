//go:build windows && btspike

package bluetooth

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Interface identifiers that the diagnostic requests. They come from the
// Windows metadata; the identifiers of the spike interfaces are in
// spike_windows_winrt.go.
var (
	iidIUnknown           = mustGUID("00000000-0000-0000-c000-000000000046")
	iidIActivationFactory = mustGUID("00000035-0000-0000-c000-000000000046")
)

// RunDiag prints the ABI steps of the adapter activation, then the role flags
// when the activation works. Every line is written to the console and to
// T43-diag.txt as soon as the step finished, so a fault in a later step still
// leaves the record of the earlier ones.
func RunDiag(ctx context.Context, logf func(string, ...any)) error {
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

	emit(fmt.Sprintf("abi goos=%s goarch=%s packaged=%v",
		runtime.GOOS, runtime.GOARCH, currentPackageIdentity()))

	rt, err := winrt.New()
	if err != nil {
		emit("apartment failed: " + err.Error())
		return err
	}
	defer func() { _ = rt.Close() }()

	verdict := rt.Inspect(winrt.InspectRequest{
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
		Control: &winrt.InspectMethod{Name: "GetDeviceSelector", Slot: slotAdapterStaticsSelector, Text: true},
	}, emit)
	emit("verdict first failure: " + verdict)
	if verdict != "none" {
		return ErrSpike("the adapter activation failed; see the verdict line")
	}

	flags, err := readRoleFlags(ctx, rt)
	if err != nil {
		emit("roles failed: " + err.Error())
		return err
	}
	emit(fmt.Sprintf("roles low_energy=%v central=%v peripheral=%v classic=%v offload=%v extended=%v max_advertisement=%d radio=%s %s",
		flags.LowEnergy, flags.Central, flags.Peripheral, flags.Classic,
		flags.AdvertisementOffload, flags.ExtendedAdvertisement, flags.MaxAdvertisementBytes,
		flags.RadioKind, flags.RadioState))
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
