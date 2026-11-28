// Package trustagedefs renders the opportunities Trustage workflow
// definitions for the namespace they are deployed in and attaches the
// authentication their HTTP steps use to reach the opportunities admin
// endpoints.
//
// Trustage (v0.6.x) expands only {{ payload/metadata/vars }} templates and has
// no secrets store, so a literal "${ADMIN_SHARED_SECRET}" header reached the
// apps verbatim and every cron got 401/403. Definitions now carry a
// ${NAMESPACE} placeholder that the crawler resolves before syncing, and every
// http.request step gets one of two auth modes:
//
//   - service (default): the step declares auth: {mode: service}. Trustage
//     attaches its own short-lived OAuth2 service token, which the apps
//     verify like any JWT (httpmw.AdminAuthConfig.ServiceCallers). No secret
//     is stored in Trustage. Needs TRUSTAGE_SERVICE_AUTH_HOSTS to list the
//     opportunities hosts and Trustage's token audiences to include them.
//   - admin_token: the step sends X-Admin-Token with the crawler's
//     ADMIN_TOKEN. Trustage stores that value in plain text in its workflow
//     rows; use it only where service auth is unavailable.
package trustagedefs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// Step auth modes (TRUSTAGE_WORKFLOW_AUTH).
const (
	AuthModeService    = "service"
	AuthModeAdminToken = "admin_token"
)

// SignatureNone is the signature of a definition whose steps carry no auth.
const SignatureNone = "none"

const (
	adminTokenHeader = "X-Admin-Token"
	httpRequestType  = "http.request"
)

// DefaultServiceAccountNamespaceFile is where Kubernetes mounts the pod's
// namespace.
const DefaultServiceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// StepAuth is the authentication attached to every http.request step.
type StepAuth struct {
	mode  string
	token string
}

// NewStepAuth validates a TRUSTAGE_WORKFLOW_AUTH mode. An empty mode means
// service. admin_token requires the crawler's ADMIN_TOKEN.
func NewStepAuth(mode, adminToken string) (StepAuth, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", AuthModeService:
		return StepAuth{mode: AuthModeService}, nil
	case AuthModeAdminToken:
		token := strings.TrimSpace(adminToken)
		if token == "" {
			return StepAuth{}, errors.New("trustage workflow auth admin_token requires ADMIN_TOKEN")
		}
		if err := httpmw.ValidateSharedSecret("ADMIN_TOKEN", token); err != nil {
			return StepAuth{}, fmt.Errorf("trustage workflow auth admin_token: %w", err)
		}
		return StepAuth{mode: AuthModeAdminToken, token: token}, nil
	default:
		return StepAuth{}, fmt.Errorf("unknown trustage workflow auth mode %q (want %q or %q)",
			mode, AuthModeService, AuthModeAdminToken)
	}
}

// Mode returns the auth mode.
func (a StepAuth) Mode() string { return a.mode }

// Apply sets the step's auth on an http.request input map, replacing any
// auth or X-Admin-Token the input already had.
func (a StepAuth) Apply(input map[string]any) {
	delete(input, "auth")
	headers, _ := input["headers"].(map[string]any)
	if headers != nil {
		delete(headers, adminTokenHeader)
	}
	switch a.mode {
	case AuthModeAdminToken:
		if headers == nil {
			headers = map[string]any{}
			input["headers"] = headers
		}
		headers[adminTokenHeader] = a.token
	default:
		input["auth"] = map[string]any{"mode": AuthModeService}
	}
}

// Signature identifies the auth so callers can detect stored definitions
// whose auth differs from the configured one. It never contains the token.
func (a StepAuth) Signature() string {
	if a.mode == AuthModeAdminToken {
		return tokenSignature(a.token)
	}
	return AuthModeService
}

func tokenSignature(token string) string {
	sum := sha256.Sum256([]byte(token))
	return AuthModeAdminToken + ":" + hex.EncodeToString(sum[:8])
}

// SignatureOf returns the auth signature of the first http.request step in a
// stored workflow DSL.
func SignatureOf(dsl *structpb.Struct) string {
	if dsl == nil {
		return SignatureNone
	}
	for _, step := range dsl.GetFields()["steps"].GetListValue().GetValues() {
		call := step.GetStructValue().GetFields()["call"].GetStructValue()
		if call.GetFields()["action"].GetStringValue() != httpRequestType {
			continue
		}
		input := call.GetFields()["input"].GetStructValue().GetFields()
		if input["auth"].GetStructValue().GetFields()["mode"].GetStringValue() == AuthModeService {
			return AuthModeService
		}
		if tok := input["headers"].GetStructValue().GetFields()[adminTokenHeader].GetStringValue(); tok != "" {
			return tokenSignature(tok)
		}
		return SignatureNone
	}
	return SignatureNone
}

// Vars are the values substituted for ${...} placeholders.
type Vars struct {
	// Namespace replaces ${NAMESPACE}: the Kubernetes namespace the
	// opportunities apps run in.
	Namespace string
}

func (v Vars) lookup(name string) (string, bool) {
	switch name {
	case "NAMESPACE":
		return v.Namespace, strings.TrimSpace(v.Namespace) != ""
	default:
		return "", false
	}
}

var placeholderRE = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)

// RenderDir renders every top-level *.json definition in src into dst:
// placeholders are substituted (an unknown or unset one is an error, so no
// literal "${...}" ever reaches Trustage) and auth is applied to every
// http.request step. Subdirectories and other files are skipped. It returns
// the number of definitions written.
func RenderDir(src, dst string, vars Vars, auth StepAuth) (int, error) {
	if auth.mode == "" {
		return 0, errors.New("trustagedefs: step auth is not configured")
	}
	if vars.Namespace != "" {
		if err := validateNamespace(vars.Namespace); err != nil {
			return 0, fmt.Errorf("trustagedefs: %w", err)
		}
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, fmt.Errorf("trustagedefs: read %s: %w", src, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		out, rerr := renderFile(filepath.Join(src, name), vars, auth)
		if rerr != nil {
			return 0, fmt.Errorf("trustagedefs: %s: %w", name, rerr)
		}
		if werr := os.WriteFile(filepath.Join(dst, name), out, 0o600); werr != nil {
			return 0, fmt.Errorf("trustagedefs: write %s: %w", name, werr)
		}
	}
	return len(names), nil
}

func renderFile(path string, vars Vars, auth StepAuth) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var def any
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	// Substitute inside decoded string values, never in the raw text, so a
	// value cannot change the JSON structure.
	var missing []string
	def = expandPlaceholders(def, vars.lookup, &missing)
	if len(missing) > 0 {
		return nil, fmt.Errorf("unresolved placeholder(s) %s", strings.Join(missing, ", "))
	}
	applyToSteps(def, auth)
	return json.MarshalIndent(def, "", "  ")
}

// expandPlaceholders replaces ${NAME} in every string value (and map key) of
// a decoded JSON document. Unknown or unset names are appended to missing.
func expandPlaceholders(node any, lookup func(string) (string, bool), missing *[]string) any {
	expand := func(str string) string {
		return placeholderRE.ReplaceAllStringFunc(str, func(m string) string {
			name := placeholderRE.FindStringSubmatch(m)[1]
			val, ok := lookup(name)
			if !ok {
				*missing = append(*missing, name)
				return m
			}
			return val
		})
	}
	switch v := node.(type) {
	case string:
		return expand(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[expand(k)] = expandPlaceholders(child, lookup, missing)
		}
		return out
	case []any:
		for i, child := range v {
			v[i] = expandPlaceholders(child, lookup, missing)
		}
		return v
	default:
		return v
	}
}

// applyToSteps walks the definition and applies auth to every http.request
// call, including steps nested in branches.
func applyToSteps(node any, auth StepAuth) {
	switch v := node.(type) {
	case map[string]any:
		if call, ok := v["call"].(map[string]any); ok && call["action"] == httpRequestType {
			if input, ok := call["input"].(map[string]any); ok {
				auth.Apply(input)
			}
		}
		for _, child := range v {
			applyToSteps(child, auth)
		}
	case []any:
		for _, child := range v {
			applyToSteps(child, auth)
		}
	}
}

// namespaceRE is a Kubernetes namespace name: a DNS-1123 label.
var namespaceRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validateNamespace(ns string) error {
	if len(ns) > 63 || !namespaceRE.MatchString(ns) {
		return fmt.Errorf("namespace %q is not a DNS-1123 label (lowercase alphanumerics and '-', at most 63 characters)", ns)
	}
	return nil
}

// ResolveNamespace returns the namespace for ${NAMESPACE}: explicit when
// set, else POD_NAMESPACE, else the pod's service-account namespace file.
// The result must be a DNS-1123 label.
func ResolveNamespace(explicit, serviceAccountFile string) (string, error) {
	ns := strings.TrimSpace(explicit)
	if ns == "" {
		ns = strings.TrimSpace(os.Getenv("POD_NAMESPACE"))
	}
	if ns == "" && serviceAccountFile != "" {
		if raw, err := os.ReadFile(serviceAccountFile); err == nil {
			ns = strings.TrimSpace(string(raw))
		}
	}
	if ns == "" {
		return "", errors.New("namespace unknown: set WORKFLOW_NAMESPACE (or POD_NAMESPACE)")
	}
	if err := validateNamespace(ns); err != nil {
		return "", err
	}
	return ns, nil
}
