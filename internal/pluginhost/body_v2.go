package pluginhost

import "bytes"

// Only the native adapter can guarantee that the receiver will not mutate its input.
func (a *rpcPluginAdapter) binaryAdapter() bool { return a.UsesV2() }
func (a *rpcPluginAdapter) rpcReadOnly() bool   { return a != nil }
func binaryAdapter(v any) bool {
	a, ok := v.(interface{ binaryAdapter() bool })
	return ok && a.binaryAdapter()
}
func rpcReadOnly(v any) bool {
	a, ok := v.(interface{ rpcReadOnly() bool })
	return ok && a.rpcReadOnly()
}
func bodyForCall(src []byte, binary, stable bool) []byte {
	if binary && stable {
		return src
	}
	return bytes.Clone(src)
}

// Native calls snapshot unstable data at the guard before asynchronous handoff, not per field.
func adapterBody(src []byte, capability any) []byte {
	return bodyForCall(src, binaryAdapter(capability), true)
}

// readOnlyAdapterBody avoids cloning immutable slices passed to RPC adapters
// (both ABI v1 JSON and ABI v2 binary), which serialize inputs read-only and
// return freshly decoded owned outputs.
func readOnlyAdapterBody(src []byte, capability any) []byte {
	if rpcReadOnly(capability) {
		return src
	}
	return adapterBody(src, capability)
}
