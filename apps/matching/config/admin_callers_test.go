package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
)

// Trustage's tenancy service account is service_trustage, and that is the
// service_name the identity token hook emits; a default of "trustage"
// matched no token and refused every Trustage service-auth step.
func TestAdminServiceCallers_DefaultIsTrustageServiceAccount(t *testing.T) {
	t.Setenv("ADMIN_SERVICE_CALLERS", "restored-after-test")
	if err := os.Unsetenv("ADMIN_SERVICE_CALLERS"); err != nil {
		t.Fatal(err)
	}
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.AdminServiceCallers != "service_trustage" {
		t.Fatalf("ADMIN_SERVICE_CALLERS default = %q, want service_trustage", cfg.AdminServiceCallers)
	}
}
