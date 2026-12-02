//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// Characteristic identifies one characteristic of the local service.
type Characteristic uint8

// Characteristics of the local service.
const (
	CharacteristicMetadata Characteristic = iota + 1
	CharacteristicUplink
	CharacteristicDownlink
	CharacteristicControl
)

// GattCharacteristicProperties flags of the WinRT projection.
const (
	propertyRead             uint32 = 0x02
	propertyWriteWithoutResp uint32 = 0x04
	propertyWrite            uint32 = 0x08
	propertyNotify           uint32 = 0x10
	propertyIndicate         uint32 = 0x20
)

// protocolErrorCode is the ATT error that a rejected read or write reports.
const protocolErrorCode uint8 = 0x0d

// characteristicSpec describes one characteristic of the fixed service tree.
type characteristicSpec struct {
	// ID is the process-local characteristic kind.
	ID Characteristic
	// UUID is the project-owned characteristic UUID.
	UUID uuid.UUID
	// Properties holds the GattCharacteristicProperties flags.
	Properties uint32
}

// serviceModel is the fixed service tree of the bearer.
type serviceModel struct {
	// UUID is the project-owned service UUID.
	UUID uuid.UUID
	// Characteristics are the characteristics in registration order.
	Characteristics []characteristicSpec
}

// projectService returns the frozen service tree. Every UUID comes from the
// shared core constants, so the Windows service cannot drift from the other
// backends.
func projectService() serviceModel {
	return serviceModel{
		UUID: corebt.ServiceUUID,
		Characteristics: []characteristicSpec{
			{ID: CharacteristicMetadata, UUID: corebt.MetadataUUID, Properties: propertyRead | propertyIndicate},
			{ID: CharacteristicUplink, UUID: corebt.UplinkUUID, Properties: propertyWriteWithoutResp},
			{ID: CharacteristicDownlink, UUID: corebt.DownlinkUUID, Properties: propertyNotify},
			{ID: CharacteristicControl, UUID: corebt.ControlUUID, Properties: propertyWrite | propertyIndicate},
		},
	}
}

// String returns the short name of the characteristic.
func (c Characteristic) String() string {
	switch c {
	case CharacteristicMetadata:
		return "metadata"
	case CharacteristicUplink:
		return "uplink"
	case CharacteristicDownlink:
		return "downlink"
	case CharacteristicControl:
		return "control"
	default:
		return "unknown"
	}
}

// readable reports whether a central may read the characteristic.
func (c Characteristic) readable() bool { return c == CharacteristicMetadata }

// writable reports whether a central may write the characteristic.
func (c Characteristic) writable() bool {
	return c == CharacteristicUplink || c == CharacteristicControl
}

// notifiable reports whether the characteristic supports notifications.
func (c Characteristic) notifiable() bool { return c == CharacteristicDownlink }

// writeStatus is the result of one write request.
type writeStatus uint8

// Results of a write request.
const (
	writeAccepted writeStatus = iota
	writeRejected
)

// writeOutcome tells the platform how to answer a write request. A write
// without response is never answered, even when it is rejected.
type writeOutcome struct {
	status  writeStatus
	respond bool
}

// clientRef identifies one platform client. The device identifier is opaque,
// stays in memory and is never logged. The generation changes when a device
// reconnects, so a late callback of an older generation is ignored.
type clientRef struct {
	id  string
	gen uint64
}

// serverEvents receives the platform GATT callbacks. A callback runs on the
// platform event thread and must not block.
type serverEvents interface {
	// Read returns the metadata slice for one read request.
	Read(client clientRef, offset, length int) ([]byte, error)
	// Write accepts one write request and reports how to answer it.
	Write(client clientRef, kind Characteristic, value []byte, offset int, withResponse bool) writeOutcome
	// Subscribed reports that a client subscribed to or unsubscribed from the
	// downlink and carries the current notification size.
	Subscribed(client clientRef, subscribed bool, maxNotification int)
	// NotificationSizeChanged reports a lower notification limit of a client.
	NotificationSizeChanged(client clientRef, size int)
	// SessionClosed reports that a client session ended.
	SessionClosed(client clientRef)
}

// serverPlatform is the WinRT GATT service and advertisement of one peripheral.
// The Windows binding implements it; a fake implements it in tests.
type serverPlatform interface {
	// Start creates the provider and the service tree and registers every
	// handler.
	Start(ctx context.Context, model serviceModel, events serverEvents) error
	// Notify sends one value to one subscribed client and calls done when the
	// platform completed the notification.
	Notify(client clientRef, kind Characteristic, value []byte, done func(error)) error
	// StartAdvertising publishes the service with the given parameters.
	StartAdvertising(ctx context.Context, mode advertisementMode) error
	// StopAdvertising stops the current advertisement.
	StopAdvertising() error
	// AdvertisementStatus returns the last advertisement status.
	AdvertisementStatus() advertisementStatus
	// AdvertisementChanged is signaled when the advertisement status changes.
	AdvertisementChanged() <-chan struct{}
	// Close removes every handler and releases every object.
	Close() error
}

// advertisementStatus mirrors GattServiceProviderAdvertisementStatus.
type advertisementStatus int32

// Advertisement states reported by the platform.
const (
	advertisementCreated            advertisementStatus = 0
	advertisementStopped            advertisementStatus = 1
	advertisementStarted            advertisementStatus = 2
	advertisementAborted            advertisementStatus = 3
	advertisementStartedWithoutData advertisementStatus = 4
)

// String returns the short name of the advertisement state.
func (s advertisementStatus) String() string {
	switch s {
	case advertisementCreated:
		return "created"
	case advertisementStopped:
		return "stopped"
	case advertisementStarted:
		return "started"
	case advertisementAborted:
		return "aborted"
	case advertisementStartedWithoutData:
		return "started_without_all_data"
	default:
		return fmt.Sprintf("status_%d", int32(s))
	}
}

// live reports whether the state means the advertisement is on air.
func (s advertisementStatus) live() bool {
	return s == advertisementStarted || s == advertisementStartedWithoutData
}

// advertisementMode is one advertisement parameter set.
type advertisementMode struct {
	// Discoverable publishes the flags that make the service visible.
	Discoverable bool
	// Connectable accepts a connection.
	Connectable bool
}

// defaultAdvertisementMode is the mandatory discoverable and connectable mode.
var defaultAdvertisementMode = advertisementMode{Discoverable: true, Connectable: true}

// fallbackAdvertisementMode drops the OS friendly name when it crowds out the
// service UUID. The UUID stays in the main advertisement.
var fallbackAdvertisementMode = advertisementMode{Discoverable: false, Connectable: true}

// Errors of the peripheral.
var (
	// ErrPeripheralTimeout reports an accept or read without an event.
	ErrPeripheralTimeout = errors.New("bluetooth: no peripheral event in time")
	// ErrPeripheralClosed reports a peripheral or link that ended.
	ErrPeripheralClosed = errors.New("bluetooth: the peripheral link is closed")
	// ErrPeripheralNotStarted reports a call before Start.
	ErrPeripheralNotStarted = errors.New("bluetooth: the peripheral is not started")
	// ErrPeripheralNotSubscribed reports a notification without a central
	// subscription.
	ErrPeripheralNotSubscribed = errors.New("bluetooth: the characteristic is not subscribed")
	// ErrPeripheralValue reports an empty or oversize characteristic value.
	ErrPeripheralValue = errors.New("bluetooth: invalid characteristic value")
	// ErrPeripheralMetadata reports a metadata record above the frozen limit.
	ErrPeripheralMetadata = errors.New("bluetooth: invalid metadata record")
	// ErrPeripheralProtocol reports a malformed read or write request.
	ErrPeripheralProtocol = errors.New("bluetooth: invalid characteristic request")
	// ErrPeripheralQueueFull reports an inbound queue that cannot take a value.
	ErrPeripheralQueueFull = errors.New("bluetooth: the peripheral queue is full")
)

// clampMTU keeps an ATT payload inside the frozen range.
func clampMTU(mtu int) int {
	switch {
	case mtu < corebt.MinMTU:
		return corebt.MinMTU
	case mtu > corebt.MaxMTU:
		return corebt.MaxMTU
	default:
		return mtu
	}
}

// validateMetadata reports whether a metadata record fits the frozen limit.
func validateMetadata(metadata []byte) error {
	if len(metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrPeripheralMetadata, len(metadata))
	}
	return nil
}
