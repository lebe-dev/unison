//go:build windows

package winrt

import (
	"errors"
	"fmt"
)

// tracef passes one line to the installed receiver.
func (r *Runtime) tracef(format string, args ...any) {
	receiver := r.trace.Load()
	if receiver == nil {
		return
	}
	(*receiver)(fmt.Sprintf(format, args...))
}

// noteDrop records one delivery that the runtime did not hand to anyone. It
// runs on the COM thread that delivered the event, so it only bumps a counter
// and stores a reason.
func (r *Runtime) noteDrop(reason string) {
	r.dropped.Add(1)
	r.dropReason.Store(&reason)
}

// queryLogLimit bounds the recorded requests, so a chatty caller cannot grow
// the log without a bound.
const queryLogLimit = 32

// logQuery records one QueryInterface answer of a callback object. It runs on
// the COM thread that asked, so it only appends to a bounded slice.
func (r *Runtime) logQuery(iid GUID, ok bool) {
	r.queryMu.Lock()
	defer r.queryMu.Unlock()
	if len(r.queries) >= queryLogLimit {
		r.queries = r.queries[len(r.queries)-queryLogLimit+1:]
	}
	r.queries = append(r.queries, QueryAnswer{IID: iid, OK: ok})
}

// codeOfError returns the result code that a failed call carried. A nil error
// reports success.
func codeOfError(err error) HResult {
	if err == nil {
		return 0
	}
	var code HResult
	if errors.As(err, &code) {
		return code
	}
	return HResultFail
}
