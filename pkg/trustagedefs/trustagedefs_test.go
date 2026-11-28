package trustagedefs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/trustagedefs"
)

const defWithPlaceholders = `{
  "version": "1.0",
  "name": "opportunities.test.sweep",
  "steps": [
    {
      "id": "sweep",
      "type": "call",
      "call": {
        "action": "http.request",
        "input": {
          "url": "http://opportunities-crawler.${NAMESPACE}.svc/admin/sweep",
          "method": "POST",
          "headers": {"Content-Type": "application/json", "X-Admin-Token": "stale-literal"},
          "body": {}
        }
      }
    }
  ],
  "schedules": [{"name": "opportunities.test.sweep.default", "cron_expr": "*/2 * * * *"}]
}`

func writeDef(t *testing.T, dir, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
}

func readStepInput(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var def map[string]any
	require.NoError(t, json.Unmarshal(raw, &def))
	step := def["steps"].([]any)[0].(map[string]any)
	return step["call"].(map[string]any)["input"].(map[string]any)
}

func TestNewStepAuth(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		token   string
		want    string
		wantErr string
	}{
		{name: "default is service", mode: "", want: trustagedefs.AuthModeService},
		{name: "service", mode: "service", want: trustagedefs.AuthModeService},
		{name: "admin token", mode: "admin_token", token: "0123456789abcdef", want: trustagedefs.AuthModeAdminToken},
		{name: "weak admin token", mode: "admin_token", token: "t0k", wantErr: "too short"},
		{name: "admin token needs a token", mode: "admin_token", wantErr: "ADMIN_TOKEN"},
		{name: "unknown mode", mode: "bearer", wantErr: "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, err := trustagedefs.NewStepAuth(tc.mode, tc.token)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, a.Mode())
		})
	}
}

func TestRenderDir_ServiceAuth(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeDef(t, src, "sweep.json", defWithPlaceholders)
	writeDef(t, src, "README.md", "not a definition ${IGNORED}")
	require.NoError(t, os.Mkdir(filepath.Join(src, "examples"), 0o700))
	writeDef(t, filepath.Join(src, "examples"), "doc-only.json", `{"name":"x","url":"${BILLING_INTERNAL_URL}"}`)
	auth, err := trustagedefs.NewStepAuth("service", "")
	require.NoError(t, err)

	n, err := trustagedefs.RenderDir(src, dst, trustagedefs.Vars{Namespace: "prod-opportunities"}, auth)

	require.NoError(t, err)
	require.Equal(t, 1, n)
	entries, err := os.ReadDir(dst)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only top-level .json definitions are rendered")
	in := readStepInput(t, filepath.Join(dst, "sweep.json"))
	require.Equal(t, "http://opportunities-crawler.prod-opportunities.svc/admin/sweep", in["url"])
	require.Equal(t, map[string]any{"mode": "service"}, in["auth"])
	headers := in["headers"].(map[string]any)
	require.NotContains(t, headers, "X-Admin-Token", "service mode must not ship a shared secret to trustage")
	require.Equal(t, "application/json", headers["Content-Type"])
}

func TestRenderDir_AdminTokenAuth(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeDef(t, src, "sweep.json", defWithPlaceholders)
	auth, err := trustagedefs.NewStepAuth("admin_token", "s3cret-0123456789")
	require.NoError(t, err)

	_, err = trustagedefs.RenderDir(src, dst, trustagedefs.Vars{Namespace: "dev-opportunities"}, auth)

	require.NoError(t, err)
	in := readStepInput(t, filepath.Join(dst, "sweep.json"))
	require.NotContains(t, in, "auth")
	require.Equal(t, "s3cret-0123456789", in["headers"].(map[string]any)["X-Admin-Token"])
}

func TestRenderDir_RejectsUnresolvedPlaceholders(t *testing.T) {
	tests := []struct {
		name string
		body string
		vars trustagedefs.Vars
		want string
	}{
		{name: "unknown placeholder", body: `{"name":"a","x":"${ADMIN_SHARED_SECRET}"}`, vars: trustagedefs.Vars{Namespace: "ns"}, want: "ADMIN_SHARED_SECRET"},
		{name: "namespace unset", body: defWithPlaceholders, vars: trustagedefs.Vars{}, want: "NAMESPACE"},
		{name: "invalid json", body: `{"name":`, vars: trustagedefs.Vars{Namespace: "ns"}, want: "parse"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := t.TempDir(), t.TempDir()
			writeDef(t, src, "bad.json", tc.body)
			auth, _ := trustagedefs.NewStepAuth("service", "")

			_, err := trustagedefs.RenderDir(src, dst, tc.vars, auth)

			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestRenderDir_ShippedDefinitions(t *testing.T) {
	// Every definition shipped in the crawler image must render cleanly and
	// target the configured namespace only.
	dst := t.TempDir()
	auth, _ := trustagedefs.NewStepAuth("service", "")

	n, err := trustagedefs.RenderDir(filepath.Join("..", "..", "definitions", "trustage"), dst,
		trustagedefs.Vars{Namespace: "test-ns"}, auth)

	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 12)
	entries, err := os.ReadDir(dst)
	require.NoError(t, err)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dst, e.Name()))
		require.NoError(t, err)
		body := string(raw)
		require.NotContains(t, body, "product-opportunities", e.Name())
		require.NotContains(t, body, "${", e.Name())
		require.NotContains(t, body, "X-Admin-Token", e.Name())
		require.Contains(t, body, ".test-ns.svc", e.Name())
		in := readStepInput(t, filepath.Join(dst, e.Name()))
		require.Equal(t, map[string]any{"mode": "service"}, in["auth"], e.Name())
	}
}

func TestStepAuth_ApplyAndSignature(t *testing.T) {
	svc, _ := trustagedefs.NewStepAuth("service", "")
	tokA, _ := trustagedefs.NewStepAuth("admin_token", "aaaaaaaaaaaaaaaa")
	tokB, _ := trustagedefs.NewStepAuth("admin_token", "bbbbbbbbbbbbbbbb")

	for _, a := range []trustagedefs.StepAuth{svc, tokA, tokB} {
		input := map[string]any{"url": "http://x", "headers": map[string]any{"Content-Type": "application/json"}}
		a.Apply(input)
		dsl, err := structpb.NewStruct(map[string]any{
			"steps": []any{map[string]any{"call": map[string]any{"action": "http.request", "input": input}}},
		})
		require.NoError(t, err)
		require.Equal(t, a.Signature(), trustagedefs.SignatureOf(dsl))
	}
	require.NotEqual(t, svc.Signature(), tokA.Signature())
	require.NotEqual(t, tokA.Signature(), tokB.Signature(), "a rotated token must change the signature")
	long, _ := trustagedefs.NewStepAuth("admin_token", "very-secret-admin-token")
	require.False(t, strings.Contains(long.Signature(), "very-secret-admin-token"), "signature must not embed the raw token")

	legacy, err := structpb.NewStruct(map[string]any{
		"steps": []any{map[string]any{"call": map[string]any{"action": "http.request", "input": map[string]any{"url": "http://x"}}}},
	})
	require.NoError(t, err)
	require.Equal(t, trustagedefs.SignatureNone, trustagedefs.SignatureOf(legacy))
	require.Equal(t, trustagedefs.SignatureNone, trustagedefs.SignatureOf(nil))
}

func TestResolveNamespace(t *testing.T) {
	dir := t.TempDir()
	saFile := filepath.Join(dir, "namespace")
	require.NoError(t, os.WriteFile(saFile, []byte("sa-ns\n"), 0o600))

	tests := []struct {
		name     string
		explicit string
		podNS    string
		saFile   string
		want     string
		wantErr  bool
	}{
		{name: "explicit wins", explicit: "explicit-ns", podNS: "pod-ns", saFile: saFile, want: "explicit-ns"},
		{name: "pod namespace env", podNS: "pod-ns", saFile: saFile, want: "pod-ns"},
		{name: "service account file", saFile: saFile, want: "sa-ns"},
		{name: "nothing available", saFile: filepath.Join(dir, "missing"), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("POD_NAMESPACE", tc.podNS)
			got, err := trustagedefs.ResolveNamespace(tc.explicit, tc.saFile)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestResolveNamespace_RejectsInvalidLabels(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, ns := range []string{
		"Prod-Opportunities",
		"prod_opportunities",
		"prod.opportunities",
		"-prod",
		"prod-",
		strings.Repeat("a", 64),
		`prod","auth":{"mode":"none"},"x":"`,
	} {
		t.Run(ns, func(t *testing.T) {
			t.Setenv("POD_NAMESPACE", "")
			_, err := trustagedefs.ResolveNamespace(ns, missing)
			require.ErrorContains(t, err, "DNS-1123")
		})
	}
	t.Setenv("POD_NAMESPACE", "")
	got, err := trustagedefs.ResolveNamespace(strings.Repeat("a", 63), missing)
	require.NoError(t, err)
	require.Len(t, got, 63)
}

func TestRenderDir_RejectsInvalidNamespace(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeDef(t, src, "sweep.json", defWithPlaceholders)
	auth, _ := trustagedefs.NewStepAuth("service", "")

	_, err := trustagedefs.RenderDir(src, dst, trustagedefs.Vars{Namespace: `x","auth":{"mode":"none"}`}, auth)

	require.ErrorContains(t, err, "DNS-1123")
}
