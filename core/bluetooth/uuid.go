//go:build !btspike

package bluetooth

import "github.com/google/uuid"

// ServiceUUID is the project-owned GATT service of the Bluetooth bearer.
var ServiceUUID = uuid.MustParse("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01")

// MetadataUUID is the metadata characteristic. It is readable and indicated.
var MetadataUUID = uuid.MustParse("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02")

// UplinkUUID is the uplink characteristic. It accepts write without response
// from the central.
var UplinkUUID = uuid.MustParse("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03")

// DownlinkUUID is the downlink characteristic. It notifies the central.
var DownlinkUUID = uuid.MustParse("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04")

// ControlUUID is the control characteristic. It accepts write and indicates.
var ControlUUID = uuid.MustParse("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05")
