package redact

import (
	"strings"
	"testing"
)

// templates place the password where connection strings carry one. %s is
// replaced by the password. A bare scheme-less "TOKEN@host" is left out: a
// token such as "x://y" makes it a well-formed URL with scheme "x".
var fuzzTemplates = []string{
	"nats://user:%s@nats.queue.svc:4222/subject?jetstream=true",
	"redis://:%s@valkey:6379/0",
	"http://brd-customer-1-zone-z:%s@brd.superproxy.io:33335",
	"postgres://app:%s@db:5432/app?sslmode=disable",
	"nats://%s@nats:4222",
	"nats://u:%s@h1:4222,nats://u:%s@h2:4222",
	"user:%s@host:4222",
	"u:%s@h1:4222,nats://u:%s@h2:4222",
	"https://acct.blob.core.windows.net/c?sv=1&sig=%s",
	"nats://nats:4222/s?jetstream=true&password=%s",
}

// queryTemplates carry the password as a query value, where an unescaped
// '&' or space would end it in any URL parser; those cores are skipped.
var queryTemplates = map[string]bool{
	"https://acct.blob.core.windows.net/c?sv=1&sig=%s": true,
	"nats://nats:4222/s?jetstream=true&password=%s":    true,
}

// keywordTemplate is a libpq keyword DSN; the password is single-quoted, as
// libpq requires for values with spaces or quotes.
const keywordTemplate = "host=db user=app password='%s' dbname=app"

// FuzzURL: no password injected into a connection string survives URL().
func FuzzURL(f *testing.F) {
	for _, seed := range []string{"s3cret", "pa/ss", "a#b?c", "000 ", "p@ss", "x://y", "p,nats://q", "%zz", "ab&c=d", "REDACTED!", "üñí"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, core string) {
		// Wrap the fuzzed core in markers so a surviving password is
		// unambiguous, and skip cores that occur in the template itself.
		pass := "Qz" + core + "Zq"
		for _, tmpl := range append(fuzzTemplates, keywordTemplate) {
			if tmpl == keywordTemplate && strings.ContainsAny(core, "'\\") {
				continue
			}
			if queryTemplates[tmpl] && strings.ContainsAny(core, "& \t\n\r\v\f") {
				continue
			}
			in := strings.ReplaceAll(tmpl, "%s", pass)
			got := URL(in)
			if strings.Contains(got, pass) {
				t.Fatalf("URL(%q) = %q leaks the password %q", in, got, pass)
			}
			// The core alone must not survive either, unless it also shows
			// up when the password is empty (it is then template text or
			// redaction output such as "TED@").
			baseline := URL(strings.ReplaceAll(tmpl, "%s", "QzZq"))
			if len(strings.TrimSpace(core)) >= 4 && !strings.Contains(strings.ReplaceAll(tmpl, "%s", ""), core) &&
				!strings.Contains(baseline, core) && strings.Contains(got, core) {
				t.Fatalf("URL(%q) = %q leaks the password core %q", in, got, core)
			}
		}
	})
}
