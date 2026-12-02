package service

// IntFn reads an int knob on every use. The crawler builds these from the
// runtime crawl settings (pkg/crawlsettings), so an admin change applies
// without a restart; tests and callers without settings use StaticInt.
type IntFn func() int

// StaticInt is an IntFn that always returns n.
func StaticInt(n int) IntFn { return func() int { return n } }

// resolve returns fn's value, or fallback when fn is nil.
func (fn IntFn) resolve(fallback int) int {
	if fn == nil {
		return fallback
	}
	return fn()
}
