package service

import (
	"errors"
	"net"
	"regexp"
	"syscall"
)

// CodeInfraUnavailable is the page-completed code of a slice that failed on
// the crawler's own network (the cluster DNS resolver answering SERVFAIL or
// timing out, no route out of the node), not on the source. Like a 429 the
// run backs off and resumes; the source's health, failure count and waiting
// state do not change.
const CodeInfraUnavailable = "infra_unavailable"

// infraFailureText matches the same failures once a connector has flattened
// the error to text: a lookup our resolver answered with SERVFAIL, timed out
// on or refused, and a node with no network.
var infraFailureText = regexp.MustCompile(
	`lookup \S+ on \S+: (server misbehaving|.*i/o timeout|.*connection refused)|network is unreachable|network is down`)

// isInfraFailure reports whether err is a failure of the crawler's own
// network rather than of the source. A name that does not exist (NXDOMAIN),
// a refused or timed-out connection to the site, a TLS or HTTP error and a
// parse failure are the source's.
func isInfraFailure(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return !dnsErr.IsNotFound && (dnsErr.IsTimeout || dnsErr.IsTemporary || dnsErr.Err == "server misbehaving")
	}
	if errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.ENETDOWN) {
		return true
	}
	return infraFailureText.MatchString(err.Error())
}
