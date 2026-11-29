// Package oidcboot loads an app's Frame configuration and, when an OAuth2
// issuer is configured, its OIDC discovery document and JWKS before the
// service is built.
//
// Frame's JWT authenticator reads the JWKS URL and key data from the config
// once, when the service is constructed. config.FromEnv never loads them, so
// an app that relied on a side effect (token-endpoint resolution) to fill them
// served 401 to every request whenever discovery was down at pod start, while
// staying Ready. Load retries discovery for a bounded time and returns an
// error instead, so main exits non-zero and the pod restarts rather than
// serving without keys.
package oidcboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/util"
)

const (
	defaultAttempts       = 10
	defaultInitialBackoff = time.Second
	defaultMaxBackoff     = 10 * time.Second
)

type options struct {
	attempts       int
	initialBackoff time.Duration
	maxBackoff     time.Duration
}

// Option tunes the discovery retry policy.
type Option func(*options)

// WithAttempts sets how many discovery attempts are made (minimum 1).
func WithAttempts(n int) Option {
	return func(o *options) {
		if n > 0 {
			o.attempts = n
		}
	}
}

// WithBackoff sets the first wait between attempts and its cap. The wait
// doubles after every failed attempt.
func WithBackoff(initial, maxWait time.Duration) Option {
	return func(o *options) {
		if initial > 0 {
			o.initialBackoff = initial
		}
		if maxWait > 0 {
			o.maxBackoff = maxWait
		}
	}
}

// Load parses T from the environment. When T carries Frame OAuth2 settings
// and OAUTH2_SERVICE_URI is set, it also loads OIDC discovery and the JWKS,
// retrying transient failures. It returns an error when discovery never
// answers, when the JWKS holds no keys, or when the resulting OAuth2 config
// is invalid (for example OAUTH2_RESOURCE_AUDIENCE missing); configuration
// errors are not retried.
func Load[T any](ctx context.Context, opts ...Option) (T, error) {
	o := options{
		attempts:       defaultAttempts,
		initialBackoff: defaultInitialBackoff,
		maxBackoff:     defaultMaxBackoff,
	}
	for _, opt := range opts {
		opt(&o)
	}

	cfg, err := fconfig.FromEnv[T]()
	if err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}

	oauthCfg, ok := any(&cfg).(fconfig.ConfigurationOAUTH2)
	if !ok || strings.TrimSpace(oauthCfg.GetOauth2ServiceURI()) == "" {
		return cfg, nil
	}

	wait := o.initialBackoff
	var lastErr error
	for attempt := 1; attempt <= o.attempts; attempt++ {
		lastErr = loadOnce(ctx, oauthCfg)
		if lastErr == nil {
			return cfg, nil
		}
		if discoveryLoaded(oauthCfg) {
			// Discovery and JWKS were fetched; the remaining error is a
			// configuration or key-set problem that retrying cannot fix.
			return cfg, fmt.Errorf("oauth2 config: %w", lastErr)
		}
		if attempt == o.attempts {
			break
		}
		util.Log(ctx).WithError(lastErr).
			WithField("attempt", attempt).
			WithField("issuer", oauthCfg.GetOauth2ServiceURI()).
			Warn("oidc discovery failed; retrying")
		select {
		case <-ctx.Done():
			return cfg, fmt.Errorf("oidc discovery: %w", ctx.Err())
		case <-time.After(wait):
		}
		wait = min(wait*2, o.maxBackoff)
	}
	if ctx.Err() != nil {
		return cfg, fmt.Errorf("oidc discovery: %w", ctx.Err())
	}
	return cfg, fmt.Errorf("oidc discovery from %s failed after %d attempts: %w",
		oauthCfg.GetOauth2ServiceURI(), o.attempts, lastErr)
}

func loadOnce(ctx context.Context, cfg fconfig.ConfigurationOAUTH2) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cfg.LoadOauth2Config(ctx); err != nil {
		return err
	}
	return validateJWKS(cfg.GetOauth2WellKnownJwkData())
}

// discoveryLoaded reports whether discovery and the JWKS were fetched, so a
// remaining error (invalid config, unusable key set) is not a network one.
// Frame keeps fetched JWKS data, so a retry would not refetch it anyway.
func discoveryLoaded(cfg fconfig.ConfigurationOAUTH2) bool {
	return cfg.GetOauth2Issuer() != "" && strings.TrimSpace(cfg.GetOauth2WellKnownJwkData()) != ""
}

func validateJWKS(data string) error {
	if strings.TrimSpace(data) == "" {
		return errors.New("JWKS is empty")
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal([]byte(data), &set); err != nil {
		return fmt.Errorf("JWKS is not valid JSON: %w", err)
	}
	if len(set.Keys) == 0 {
		return errors.New("JWKS has no keys")
	}
	return nil
}
