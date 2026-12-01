package winrt

// The seams that the adapter, the GATT server and the GATT client depend on.
var (
	_ Factory   = (*Runtime)(nil)
	_ Interface = Object{}
	_ Operation = (*AsyncOperation)(nil)
	_ Handle    = (*eventSubscription)(nil)
)
