//go:build windows && !btspike

package bluetooth

import (
	"context"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Runtime class, slots and values of the advertisement watcher.
const (
	centralClassWatcher = "Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher"

	centralSlotSetScanningMode = 12
	centralSlotStart           = 17
	centralSlotStop            = 18
	centralSlotReceived        = 19
	centralSlotRemoveReceived  = 20
	centralSlotAllowExtended   = 7
	centralSlotArgsAddress     = 7
	centralSlotArgsType        = 8
	centralSlotArgsBody        = 10
	centralSlotAdvertisementUU = 10
	centralScanModeActive      = 1
)

// Interface identifiers of the advertisement watcher and an advertisement.
var (
	iidCentralWatcher       = radioGUID("a6ac336f-f3d3-4297-8d6c-c81ea6623f40")
	iidCentralWatcher2      = radioGUID("01bf26bc-b164-5805-90a3-e8a7997ff225")
	iidCentralAdvertisement = radioGUID("066fb2b7-33d1-4e7d-8367-cf81d0f79653")
	iidCentralVectorGUID    = radioGUID("482e676d-b913-5ec1-afa8-5f96922e94ae")
	centralServiceGUID      = radioGUID(corebt.ServiceUUID.String())
)

// NewWatcher creates one advertisement watcher over the runtime.
func (p *winClientPlatform) NewWatcher() (watcher, error) {
	value, err := p.rt.Instance(centralClassWatcher, iidCentralWatcher)
	if err != nil {
		return nil, mapCentralError(err)
	}
	object, err := centralObjectOf(value)
	if err != nil {
		centralClose(value)
		return nil, err
	}
	return &winWatcher{rt: p.rt, object: object}, nil
}

// winWatcher is one WinRT advertisement watcher.
type winWatcher struct {
	rt     *winrt.Runtime
	object winrt.Object

	mu      sync.Mutex
	started bool
	sub     winrt.Handle
	stopCh  chan struct{}
	done    chan struct{}
	queue   chan winrt.Object

	releaseOnce sync.Once
}

// Start starts the watcher with the active scanning mode. Extended
// advertisements are enabled when the OS exposes the second interface.
func (w *winWatcher) Start(ctx context.Context, deliver func(advertisement)) error {
	if deliver == nil {
		return corebt.ErrLinkLost
	}

	queue := make(chan winrt.Object, advertisementQueue)
	stopCh := make(chan struct{})
	done := make(chan struct{})

	sink := func(_, args winrt.Object) {
		owned, err := w.rt.Own(args)
		if err != nil {
			return
		}
		object, ok := owned.(winrt.Object)
		if !ok {
			return
		}
		select {
		case <-stopCh:
			_ = object.ReleaseCallback()
			return
		default:
		}
		select {
		case queue <- object:
		case <-stopCh:
			_ = object.ReleaseCallback()
		default:
			_ = object.ReleaseCallback()
		}
	}

	sub, err := w.object.Subscribe(winrt.Event{
		Add:    centralSlotReceived,
		Remove: centralSlotRemoveReceived,
	}, sink)
	if err != nil {
		w.releaseObject()
		return mapCentralError(err)
	}

	if err := w.object.Call(centralSlotSetScanningMode, nil, winrt.Int32Arg(centralScanModeActive)); err != nil {
		_ = sub.Release()
		w.releaseObject()
		return mapCentralError(err)
	}
	if extended, err := w.object.QueryInterface(iidCentralWatcher2); err == nil {
		_ = extended.Call(centralSlotAllowExtended, nil, winrt.BoolArg(true))
		_ = extended.Release()
	}
	if err := w.object.Call(centralSlotStart, nil); err != nil {
		_ = sub.Release()
		w.releaseObject()
		return mapCentralError(err)
	}

	w.mu.Lock()
	w.started = true
	w.sub = sub
	w.stopCh = stopCh
	w.done = done
	w.queue = queue
	w.mu.Unlock()

	go w.run(ctx, deliver)
	return nil
}

// run parses received advertisements off the callback thread.
func (w *winWatcher) run(ctx context.Context, deliver func(advertisement)) {
	defer close(w.done)

	for {
		select {
		case <-w.stopCh:
			w.drain()
			return
		case <-ctx.Done():
			w.drain()
			return
		case args := <-w.queue:
			ad, err := w.parse(args)
			_ = args.Release()
			if err == nil {
				deliver(ad)
			}
		}
	}
}

// drain releases the advertisements that arrived after the last delivery.
func (w *winWatcher) drain() {
	for {
		select {
		case args := <-w.queue:
			_ = args.Release()
		default:
			return
		}
	}
}

// Stop stops the watcher and releases its registration.
func (w *winWatcher) Stop() {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return
	}
	w.started = false
	stopCh := w.stopCh
	done := w.done
	sub := w.sub
	w.sub = nil
	w.mu.Unlock()

	close(stopCh)
	if sub != nil {
		_ = sub.Release()
	}
	_ = w.object.Call(centralSlotStop, nil)
	<-done
	w.drain()
	w.releaseObject()
}

// releaseObject drops the watcher exactly once.
func (w *winWatcher) releaseObject() {
	w.releaseOnce.Do(func() { _ = w.object.Release() })
}

// parse reads the address and the service UUIDs of an advertisement.
func (w *winWatcher) parse(args winrt.Object) (advertisement, error) {
	address, err := centralUint64(args, centralSlotArgsAddress)
	if err != nil {
		return advertisement{}, err
	}
	body, err := centralObject(args, centralSlotArgsBody, iidCentralAdvertisement)
	if err != nil {
		return advertisement{}, err
	}
	defer centralClose(body)

	service, err := advertisementHasService(body, centralServiceGUID)
	if err != nil {
		return advertisement{}, err
	}
	return advertisement{
		address: address,
		service: service,
	}, nil
}

// advertisementHasService reports whether the advertisement carries the service
// UUID in the main advertisement or in the scan response.
func advertisementHasService(body winrt.Interface, want winrt.GUID) (bool, error) {
	uuids, err := centralObject(body, centralSlotAdvertisementUU, iidCentralVectorGUID)
	if err != nil {
		return false, err
	}
	defer centralClose(uuids)
	return centralVectorHasGUID(uuids, want)
}
