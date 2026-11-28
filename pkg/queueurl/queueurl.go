// Package queueurl checks queue URLs before they are registered with Frame.
//
// natspubsub creates a JetStream stream when a publisher or subscriber URL
// names it (stream_name + stream_subjects); a JetStream publisher URL without
// them only publishes, and every publish then fails with "no response from
// stream" until something else creates the stream. Validating at startup
// turns that silent runtime failure into a clear boot error.
package queueurl

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/pitabwire/frame/v2"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

// ValidatePublisher returns an error when a publisher URL cannot work on its
// own. ref names the publisher in the error. Credentials in the URL are never
// included in the error.
func ValidatePublisher(ref, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("publisher %s: queue URL is empty", ref)
	}
	u, err := url.Parse(raw)
	if err != nil {
		// url.Parse error text quotes fragments of the input, which may be
		// part of the password; report the redacted URL only.
		return fmt.Errorf("publisher %s: queue URL %s is not a valid URL", ref, redact.URL(raw))
	}
	if !strings.EqualFold(u.Scheme, "nats") {
		return nil
	}
	q := u.Query()
	if !strings.EqualFold(q.Get("jetstream"), "true") {
		return nil
	}
	var missing []string
	if strings.TrimSpace(q.Get("stream_name")) == "" {
		missing = append(missing, "stream_name")
	}
	if strings.TrimSpace(q.Get("stream_subjects")) == "" {
		missing = append(missing, "stream_subjects")
	}
	if len(missing) > 0 {
		return fmt.Errorf("publisher %s (subject %s): JetStream URL must set %s so the stream is created at startup; without it every publish fails until another process creates the stream",
			ref, strings.TrimPrefix(u.Path, "/"), strings.Join(missing, " and "))
	}
	return nil
}

// RegisterPublisher is frame.WithRegisterPublisher that first validates the
// URL with ValidatePublisher. An invalid URL is reported as a Frame startup
// error, so svc.Run fails at boot instead of every publish failing later.
func RegisterPublisher(ref, raw string) frame.Option {
	if err := ValidatePublisher(ref, raw); err != nil {
		return func(_ context.Context, s *frame.Service) { s.AddStartupError(err) }
	}
	return frame.WithRegisterPublisher(ref, raw)
}
