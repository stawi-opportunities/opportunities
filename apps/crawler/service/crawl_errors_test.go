package service

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsInfraFailure_SeparatesOurNetworkFromSourceFaults(t *testing.T) {
	dnsErr := func(e *net.DNSError) error {
		return &url.Error{Op: "Get", URL: "https://jobs.example.test", Err: &net.OpError{Op: "dial", Net: "tcp", Err: e}}
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"resolver SERVFAIL (typed)", dnsErr(&net.DNSError{Err: "server misbehaving", Name: "jobs.example.test", Server: "10.43.0.10:53", IsTemporary: true}), true},
		{"resolver timeout (typed)", dnsErr(&net.DNSError{Err: "i/o timeout", Name: "jobs.example.test", Server: "10.43.0.10:53", IsTimeout: true}), true},
		{"NXDOMAIN is the source's (typed)", dnsErr(&net.DNSError{Err: "no such host", Name: "gone.example.test", Server: "10.43.0.10:53", IsNotFound: true}), false},
		{"network unreachable (typed)", &url.Error{Op: "Get", URL: "https://x.test", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}}, true},
		{"network down (typed)", fmt.Errorf("fetch: %w", syscall.ENETDOWN), true},
		{"resolver SERVFAIL flattened to text", errors.New(`workday list https://x.wd3.myworkdayjobs.com/wday/cxs/x/jobs: all 5 attempts failed: do request: Post "https://x.wd3.myworkdayjobs.com/wday/cxs/x/jobs": dial tcp: lookup x.wd3.myworkdayjobs.com on 10.43.0.10:53: server misbehaving`), true},
		{"resolver read timeout flattened to text", errors.New(`dial tcp: lookup jobs.example.test on 10.43.0.10:53: read udp 10.42.0.7:41000->10.43.0.10:53: i/o timeout`), true},
		{"network unreachable flattened to text", errors.New(`dial tcp 203.0.113.5:443: connect: network is unreachable`), true},
		{"NXDOMAIN flattened to text", errors.New(`dial tcp: lookup gone.example.test on 10.43.0.10:53: no such host`), false},
		{"HTTP 403", errors.New(`sitemap https://jobs.example.test/sitemap.xml: unexpected status 403`), false},
		{"HTTP 404", errors.New(`list https://jobs.example.test/jobs: status 404 Not Found`), false},
		{"HTTP 410", errors.New(`list https://jobs.example.test/jobs: status 410 Gone`), false},
		{"parse failure", errors.New(`decode listing: invalid character '<' looking for beginning of value`), false},
		{"source connection refused", errors.New(`dial tcp 203.0.113.5:443: connect: connection refused`), false},
		{"source TLS failure", errors.New(`tls: failed to verify certificate: x509: certificate has expired`), false},
		{"source dial timeout", errors.New(`dial tcp 203.0.113.5:443: i/o timeout`), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isInfraFailure(tc.err), "error: %v", tc.err)
		})
	}
}
