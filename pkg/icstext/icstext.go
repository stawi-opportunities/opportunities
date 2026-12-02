// Package icstext escapes iCalendar (RFC 5545) TEXT property values.
package icstext

import "strings"

var escaper = strings.NewReplacer(
	`\`, `\\`,
	`;`, `\;`,
	`,`, `\,`,
	"\r\n", `\n`,
	"\n", `\n`,
	"\r", `\n`,
)

// Escape returns s as an RFC 5545 TEXT value: backslash, semicolon and
// comma are escaped and every line break (CRLF, LF or a bare CR) becomes
// the two characters `\n`, so a value can never end the property line or
// inject another property.
func Escape(s string) string {
	return escaper.Replace(s)
}
