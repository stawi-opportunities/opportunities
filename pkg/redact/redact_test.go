package redact

import (
	"strings"
	"testing"
)

func TestURL(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		secrets []string
	}{
		{name: "empty", in: "", want: ""},
		{name: "no credentials unchanged", in: "http://notification.svc:80/api", want: "http://notification.svc:80/api"},
		{
			name:    "nats user and password",
			in:      "nats://matching:s3cret@nats.queue.svc:4222/opportunity.fanout?jetstream=true&stream_name=FANOUT",
			want:    "nats://REDACTED@nats.queue.svc:4222/opportunity.fanout?jetstream=true&stream_name=FANOUT",
			secrets: []string{"s3cret", "matching:"},
		},
		{
			name:    "nats token as username",
			in:      "nats://tok3n@nats:4222",
			want:    "nats://REDACTED@nats:4222",
			secrets: []string{"tok3n"},
		},
		{
			name:    "redis password only",
			in:      "redis://:v4lkey@valkey:6379/0",
			want:    "redis://REDACTED@valkey:6379/0",
			secrets: []string{"v4lkey"},
		},
		{
			name:    "secret query parameters",
			in:      "nats://nats:4222/subj?jetstream=true&password=p1&token=t1&nkey_seed=s1&api_key=k1",
			secrets: []string{"p1", "t1", "s1", "k1"},
		},
		{
			name:    "postgres keyword DSN password",
			in:      "host=db user=app password=pg-pass dbname=app sslmode=disable",
			want:    "host=db user=app password=REDACTED dbname=app sslmode=disable",
			secrets: []string{"pg-pass"},
		},
		{
			name:    "unparseable URL with credentials",
			in:      "nats://user:p%zz@host:4222",
			want:    "nats://REDACTED@host:4222",
			secrets: []string{"p%zz", "user:"},
		},
		{
			name:    "unparseable: password with slash",
			in:      "redis://:pa/ss@host:6379",
			want:    "redis://REDACTED@host:6379",
			secrets: []string{"pa/ss", "pa", "/ss"},
		},
		{
			name:    "unparseable: user and password with slash",
			in:      "http://user:pa/ss@proxy:8080",
			want:    "http://REDACTED@proxy:8080",
			secrets: []string{"pa/ss", "user:"},
		},
		{
			name:    "password with space",
			in:      "redis://:000 @host:6379",
			want:    "redis://REDACTED@host:6379",
			secrets: []string{"000"},
		},
		{
			name:    "password with hash and question mark",
			in:      "redis://:a#b?c@host:6379",
			want:    "redis://REDACTED@host:6379",
			secrets: []string{"a#b", "b?c"},
		},
		{
			name:    "parseable but password leaks into path",
			in:      "http://u:12/ss@proxy:8080",
			want:    "http://REDACTED@proxy:8080",
			secrets: []string{"12/ss", "u:12"},
		},
		{
			name:    "comma-separated multi-server URL",
			in:      "nats://u:p1x@h1:4222,nats://u:p2y@h2:4222",
			want:    "nats://REDACTED@h2:4222",
			secrets: []string{"p1x", "p2y"},
		},
		{
			name:    "server without credentials before one with them is masked with it",
			in:      "nats://h1:4222,nats://u:p2y@h2:4222",
			want:    "nats://REDACTED@h2:4222",
			secrets: []string{"p2y"},
		},
		{
			name:    "password containing a server separator",
			in:      "nats://user:ab,nats://cd@h:4222",
			want:    "nats://REDACTED@h:4222",
			secrets: []string{"ab,", "cd"},
		},
		{
			name:    "scheme-less user:pass@host",
			in:      "user:s3cr3t@host:4222",
			want:    "REDACTED@host:4222",
			secrets: []string{"s3cr3t", "user:"},
		},
		{
			name:    "azure SAS signature",
			in:      "https://acct.blob.core.windows.net/c?sv=2022-11-02&sp=r&sig=abc%2Bdef%3D",
			want:    "https://acct.blob.core.windows.net/c?sv=2022-11-02&sp=r&sig=REDACTED",
			secrets: []string{"abc%2Bdef"},
		},
		{
			name:    "password containing at-sign",
			in:      "nats://u:p@ss@h:4222",
			want:    "nats://REDACTED@h:4222",
			secrets: []string{"p@ss", "u:p"},
		},
		{
			name:    "whitespace trimmed",
			in:      "  nats://u:pw@h:4222  ",
			want:    "nats://REDACTED@h:4222",
			secrets: []string{"pw"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := URL(tc.in)
			if tc.want != "" && got != tc.want {
				t.Fatalf("URL(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.want == "" && tc.in == "" && got != "" {
				t.Fatalf("URL(\"\") = %q, want empty", got)
			}
			for _, s := range tc.secrets {
				if strings.Contains(got, s) {
					t.Fatalf("URL(%q) = %q still contains secret %q", tc.in, got, s)
				}
			}
		})
	}
}
