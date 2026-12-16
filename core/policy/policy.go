package policy

import (
	"fmt"

	"github.com/lebe-dev/unison/core/model"
)

// Action is what happens to an incoming item.
type Action uint8

// Item outcomes.
const (
	// ActionReject drops the item: it is not recorded and not shown.
	ActionReject Action = iota
	// ActionMetadataOnly records the item and leaves fetching to the user.
	ActionMetadataOnly
	// ActionConfirm records the item and asks the user before applying it.
	ActionConfirm
	// ActionAutoApply applies the item without asking.
	ActionAutoApply
)

// String returns the name of the action.
func (a Action) String() string {
	switch a {
	case ActionMetadataOnly:
		return "metadata"
	case ActionConfirm:
		return "confirm"
	case ActionAutoApply:
		return "auto"
	default:
		return "reject"
	}
}

// ParseAction parses the name of an action.
func ParseAction(s string) (Action, error) {
	switch s {
	case "reject":
		return ActionReject, nil
	case "metadata":
		return ActionMetadataOnly, nil
	case "confirm":
		return ActionConfirm, nil
	case "auto":
		return ActionAutoApply, nil
	default:
		return ActionReject, fmt.Errorf("policy: unknown action %q", s)
	}
}

// Condition is the network condition that selects a policy row.
type Condition uint8

// Network conditions, from the most permissive to the most restrictive.
const (
	// ConditionUnknown is the zero value and is never matched by a row.
	ConditionUnknown Condition = iota
	// ConditionUnmetered is an online network without restrictions.
	ConditionUnmetered
	// ConditionMetered is a network billed by volume.
	ConditionMetered
	// ConditionRoaming is a roaming network.
	ConditionRoaming
	// ConditionDataSaver is a network with the system data saver on.
	ConditionDataSaver
	// ConditionOffline is a device without a network.
	ConditionOffline
)

// String returns the settings name of the condition.
func (c Condition) String() string {
	switch c {
	case ConditionUnmetered:
		return "unmetered"
	case ConditionMetered:
		return "metered"
	case ConditionRoaming:
		return "roaming"
	case ConditionDataSaver:
		return "data_saver"
	case ConditionOffline:
		return "offline"
	default:
		return "unknown"
	}
}

// Conditions returns the conditions that have a configurable row, from the most
// permissive to the most restrictive.
func Conditions() []Condition {
	return []Condition{ConditionUnmetered, ConditionMetered, ConditionRoaming, ConditionDataSaver}
}

// Kinds returns the content kinds that have a configurable cell.
func Kinds() []model.Kind {
	return []model.Kind{model.KindText, model.KindImage, model.KindFiles}
}

// ConditionOf maps the network state of the device to a policy condition. A
// restriction always wins over a weaker one, and a device without a network is
// reported as offline. A state without restriction flags is unmetered, which
// covers wired networks.
func ConditionOf(state model.NetworkState) Condition {
	if !state.Online {
		return ConditionOffline
	}
	switch {
	case state.DataSaver:
		return ConditionDataSaver
	case state.Roaming:
		return ConditionRoaming
	case state.Metered:
		return ConditionMetered
	default:
		return ConditionUnmetered
	}
}

// Peer is the trust state of the peer that sent an item.
type Peer struct {
	// Role is the trust role of the peer.
	Role model.Role
	// RequireConfirmation marks a Personal peer whose items are not applied
	// without user confirmation.
	RequireConfirmation bool
	// Restricted marks a Personal peer in restricted mode due to inactivity.
	// Automatic outcomes wait for the user and explicit local requests stay
	// automatic.
	Restricted bool
}

// Input describes one incoming item.
type Input struct {
	// Peer is the peer that sent the item.
	Peer Peer
	// Network is the current network state of the local device.
	Network model.NetworkState
	// Path is the connection path used to reach the peer.
	Path model.Path
	// Kind is the content kind of the item.
	Kind model.Kind
	// Size is the total payload size of the item in bytes.
	Size int64
	// Source is what triggered the local decision.
	Source model.Source
}

// Result is the outcome for one item.
type Result struct {
	// Action is what happens to the item.
	Action Action
	// Eager reports that the payload is fetched before the item is applied.
	Eager bool
	// Relay reports that the relay path may be used for the peer.
	Relay bool
}

// BluetoothKindError reports a content kind that cannot travel over the
// Bluetooth path, which carries clipboard text only.
type BluetoothKindError struct {
	// Kind is the content kind of the refused item.
	Kind model.Kind
}

// Error returns the reason of the refusal.
func (e BluetoothKindError) Error() string {
	return fmt.Sprintf("policy: %s cannot travel over Bluetooth, which carries text only", e.Kind)
}

// BluetoothRefusal returns the reason kind cannot travel over the Bluetooth
// path, or nil when it can. A transfer that has only the Bluetooth path reports
// it instead of falling back to another path.
func BluetoothRefusal(kind model.Kind) error {
	if kind == model.KindText {
		return nil
	}
	return BluetoothKindError{Kind: kind}
}

// Decide returns the outcome for in under cfg. It fails closed: an unknown
// role, kind, source or path never grants an automatic apply. A restricted
// Personal peer converts an automatic outcome into a confirmation; denials,
// metadata outcomes and explicit local requests stay unchanged.
func Decide(cfg Config, in Input) Result {
	return restrictDecision(decide(cfg, in), in)
}

// restrictDecision applies the inactivity restriction to a decided outcome.
func restrictDecision(result Result, in Input) Result {
	if result.Action == ActionAutoApply && in.Peer.Restricted && in.Peer.Role == model.RolePersonal && in.Source != model.SourceCLI {
		result.Action = ActionConfirm
		result.Eager = false
	}
	return result
}

// decide applies cfg to in without the inactivity restriction.
func decide(cfg Config, in Input) Result {
	if !valid(in) {
		return Result{Action: ActionReject}
	}
	if in.Peer.Role == model.RoleFriends && in.Source == model.SourceClipboard {
		return Result{Action: ActionReject}
	}
	if in.Path == model.PathBluetooth {
		return decideBluetooth(cfg, in)
	}

	row, ok := cfg.Row(ConditionOf(in.Network))
	if ok && in.Path == model.PathRelay && !row.Relay {
		return Result{Action: ActionReject}
	}

	relay := ok && in.Network.Online && row.Relay
	if cfg.RelayFilesOnRequest && in.Kind == model.KindFiles && in.Path == model.PathRelay && in.Source != model.SourceCLI {
		// Files travel over the relay only when the user asks for them.
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}
	if in.Source == model.SourceCLI {
		// The local user asked for the item, so it is applied without asking
		// again; the payload is fetched only while the device is online.
		return Result{Action: ActionAutoApply, Eager: in.Network.Online, Relay: relay}
	}
	if !ok {
		// No network means no transfer: the item stays in the history.
		if asksConfirmation(in.Peer) {
			return Result{Action: ActionConfirm}
		}
		return Result{Action: ActionMetadataOnly}
	}
	if asksConfirmation(in.Peer) {
		return Result{Action: ActionConfirm, Relay: relay}
	}

	cell, ok := row.Cell(in.Kind)
	if !ok {
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}
	limit := eagerLimit(cfg, cell, in.Path)
	if limit < 0 {
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}

	action := cell.Action
	if in.Source == model.SourceShare && action == ActionMetadataOnly {
		// A share is an explicit offer of the peer, so the clipboard default
		// of the cell does not apply; the size limit still does.
		action = ActionAutoApply
	}
	if action == ActionConfirm {
		return Result{Action: ActionConfirm, Relay: relay}
	}
	if action != ActionAutoApply {
		return Result{Action: action, Relay: relay}
	}
	if in.Size > limit {
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}
	return Result{Action: ActionAutoApply, Eager: true, Relay: relay}
}

// decideBluetooth returns the outcome for an item on the Bluetooth path. The
// profile carries clipboard text only: an image or a file is recorded as
// metadata and never transferred. Text is applied up to the Bluetooth limit,
// whatever the network condition and source.
func decideBluetooth(cfg Config, in Input) Result {
	row, ok := cfg.Row(ConditionOf(in.Network))
	relay := ok && in.Network.Online && row.Relay
	if in.Kind != model.KindText {
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}
	if asksConfirmation(in.Peer) {
		return Result{Action: ActionConfirm, Relay: relay}
	}
	cell := cfg.Bluetooth
	if cell.Action == ActionReject {
		return Result{Action: ActionReject}
	}
	if cell.Action == ActionConfirm {
		return Result{Action: ActionConfirm, Relay: relay}
	}
	if cell.Action != ActionAutoApply || cell.MaxSize <= 0 || in.Size > cell.MaxSize {
		return Result{Action: ActionMetadataOnly, Relay: relay}
	}
	return Result{Action: ActionAutoApply, Eager: true, Relay: relay}
}

// eagerLimit returns the largest item fetched eagerly on path, or a negative
// value when the path does not allow a transfer.
func eagerLimit(cfg Config, cell Cell, path model.Path) int64 {
	switch path {
	case model.PathLAN:
		return cell.MaxSize
	case model.PathRelay:
		return min(cell.MaxSize, cfg.RelayMaxSize)
	default:
		return -1
	}
}

// asksConfirmation reports whether the user must confirm the item.
func asksConfirmation(p Peer) bool {
	return p.RequireConfirmation || p.Role == model.RoleFriends
}

// valid reports whether every enum of in is a known value.
func valid(in Input) bool {
	switch in.Peer.Role {
	case model.RolePersonal, model.RoleFriends:
	default:
		return false
	}
	switch in.Kind {
	case model.KindText, model.KindImage, model.KindFiles:
	default:
		return false
	}
	switch in.Source {
	case model.SourceClipboard, model.SourceShare, model.SourceCLI:
	default:
		return false
	}
	return in.Size >= 0
}
