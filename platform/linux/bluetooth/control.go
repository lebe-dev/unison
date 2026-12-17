package bluetooth

import (
	"fmt"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// defaultPayload is the ATT payload of a link whose MTU is unknown. It is the
// smallest payload the fragment format works with.
const defaultPayload = corebt.MinMTU

// reportPayload returns the ATT payload of the link from the ATT MTU the
// platform reports. BlueZ reports the ATT MTU, so the payload leaves room for
// the ATT header; a value outside the frozen range uses the closest bound.
func reportPayload(att int) int {
	return peripheralClampMTU(att - 3)
}

// encodeReport returns the control value that reports an ATT payload.
func encodeReport(payload int) ([]byte, error) {
	raw, err := corebt.EncodeMTUReport(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", corebt.ErrInconsistent, err)
	}
	return raw, nil
}

// readReport reads the ATT payload of a control value written by the peer. The
// control characteristic carries only the MTU report, so an unknown value is a
// protocol error.
func readReport(value []byte) (int, error) {
	payload, err := corebt.DecodeMTUReport(value)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", corebt.ErrInconsistent, err)
	}
	return payload, nil
}
