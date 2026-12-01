package winrt

// EventToken is the token that a WinRT event registration returns. It is the
// value of the remove method of the same event.
type EventToken struct {
	Value int64
}

// Valid reports whether the token comes from a registration.
func (t EventToken) Valid() bool { return t.Value != 0 }

// Event identifies one WinRT event of an interface.
type Event struct {
	// IID is the delegate interface that the handler implements. It may be
	// zero, because an event source registers a handler without querying the
	// delegate interface.
	IID GUID
	// Add and Remove are the vtable slots of the add and remove methods.
	Add    uint16
	Remove uint16
}

// Sink receives one event delivery. The sender and the argument are borrowed:
// they live for the duration of the call and cannot be stored or released.
//
// A sink runs on a COM thread. It copies what it needs into its own queue and
// must not call the runtime, because the apartment thread may be busy.
type Sink func(sender, argument Object)

// Handle is one registered event handler.
type Handle interface {
	// Token returns the registration token.
	Token() EventToken
	// Release removes the handler and drops the callback object.
	Release() error
}

// Token returns the registration token.
func (s *eventSubscription) Token() EventToken {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// Released reports whether the handler has been removed.
func (s *eventSubscription) Released() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.released
}

// matches reports whether a delivery of the given runtime generation still
// belongs to this registration. A handler that was removed, or that belongs to
// a runtime that has been closed, drops its delivery.
func (s *eventSubscription) matches(generation uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.released && s.gen == generation
}

// markReleased switches the registration to removed exactly once.
func (s *eventSubscription) markReleased() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.released {
		return false
	}
	s.released = true
	return true
}

// remove drops the handler on the apartment thread. A runtime that is already
// closed has dropped its handlers, so a late release has nothing to do.
func (s *eventSubscription) remove() error {
	if s.rt.Closed() {
		return nil
	}
	return s.removeTracked()
}

// removeTracked drops the handler while the apartment is still alive, which is
// the case during Close even though the runtime is already marked closed.
func (s *eventSubscription) removeTracked() error {
	return unsubscribeCallback(s.rt, s)
}

// Release removes the handler and drops the callback object.
func (s *eventSubscription) Release() error {
	if s == nil {
		return ErrReleased
	}
	if !s.markReleased() {
		return ErrReleased
	}
	s.rt.forgetSub(s)
	return s.remove()
}

// Subscribe registers sink for one event of the interface.
func (o Object) Subscribe(event Event, sink Sink) (Handle, error) {
	if sink == nil {
		return nil, ErrNilSink
	}
	if err := o.check(); err != nil {
		return nil, err
	}
	ref := o.ref
	var sub *eventSubscription
	err := ref.rt.Do(func() error {
		if !ref.live() {
			return ErrReleased
		}
		generation := ref.rt.Generation()
		registered, err := subscribeEvent(ref.rt, o, event, sink, generation)
		if err != nil {
			return err
		}
		sub = registered
		ref.rt.trackSub(sub)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
}
