package main

import (
	"context"
	"errors"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
)

// audienceAuthn accepts only tokens equal to its audience.
type audienceAuthn string

func (a audienceAuthn) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	if token != string(a) {
		return ctx, errors.New("token has invalid audience")
	}
	c := &security.AuthenticationClaims{ProfileID: "p-" + token}
	return c.ClaimsToContext(ctx), nil
}

func TestAnyAudience(t *testing.T) {
	authn := anyAudience{audienceAuthn("matching"), audienceAuthn("opportunities")}
	cases := []struct {
		token   string
		wantErr bool
	}{
		{"matching", false},
		{"opportunities", false},
		{"profile", true},
	}
	for _, tc := range cases {
		t.Run(tc.token, func(t *testing.T) {
			ctx, err := authn.Authenticate(t.Context(), tc.token)
			if tc.wantErr {
				require.Error(t, err)
				require.Nil(t, security.ClaimsFromContext(ctx))
				return
			}
			require.NoError(t, err)
			require.Equal(t, "p-"+tc.token, security.ClaimsFromContext(ctx).GetProfileID())
		})
	}
}

func TestParseExtraAudiences(t *testing.T) {
	got, err := parseExtraAudiences(" https://api.example.test/opportunities ,, https://api.example.test/admin ", "https://api.example.test/matching")
	require.NoError(t, err)
	require.Equal(t, []string{"https://api.example.test/opportunities", "https://api.example.test/admin"}, got)

	got, err = parseExtraAudiences("https://api.example.test/matching", "https://api.example.test/matching")
	require.NoError(t, err)
	require.Empty(t, got, "the main audience is not repeated")

	for _, bad := range []string{"not a url", "https://api.example.test/opportunities/"} {
		_, err = parseExtraAudiences(bad, "https://api.example.test/matching")
		require.Error(t, err, bad)
	}
}
