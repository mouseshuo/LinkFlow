//go:build android || (!windows && !linux && !darwin)

package activity

// Android's traffic counters do not distinguish TCP destinations. Rely on
// app-local download evidence instead of requesting privileged access.
func webDemand() bool { return false }
