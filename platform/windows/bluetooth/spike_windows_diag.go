//go:build windows && btspike

package bluetooth

import (
	"context"
	"runtime"
	"strings"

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
// when the activation works. Every line is one short, stable statement, so a
// paste of the block shows which step a binding fails at.
func RunDiag(ctx context.Context, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	logf("diag abi goos=%s goarch=%s packaged=%v", runtime.GOOS, runtime.GOARCH, currentPackageIdentity())

	rt, err := winrt.New()
	if err != nil {
		logf("diag apartment failed: %v", err)
		return err
	}
	defer func() { _ = rt.Close() }()

	lines := rt.Inspect(winrt.InspectRequest{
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
	})
	failed := false
	for _, line := range lines {
		logf("diag %s", line)
		if verdict, ok := strings.CutPrefix(line, "verdict first failure: "); ok && verdict != "none" {
			failed = true
		}
	}
	if failed {
		return ErrSpike("the adapter activation failed; see the verdict line")
	}

	flags, err := readRoleFlags(ctx, rt)
	if err != nil {
		logf("diag roles failed: %v", err)
		return err
	}
	logf("diag roles low_energy=%v central=%v peripheral=%v classic=%v offload=%v extended=%v max_advertisement=%d radio=%s %s",
		flags.LowEnergy, flags.Central, flags.Peripheral, flags.Classic,
		flags.AdvertisementOffload, flags.ExtendedAdvertisement, flags.MaxAdvertisementBytes,
		flags.RadioKind, flags.RadioState)
	return nil
}
