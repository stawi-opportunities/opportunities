package httpx

import "net/netip"

// IsPublicAddr reports whether addr is an address the crawler may connect to
// (the same rule NewPublicClient's dialer enforces). Callers use it for a
// pre-flight refusal with a clear message; the dial-time check stays the
// security boundary (it also covers redirects and DNS rebinding).
func IsPublicAddr(addr netip.Addr) bool { return isPublicAddr(addr) }
