//go:build integration

package jobqueue_test

import (
	"os"
	"testing"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// TestMain shares one PostgreSQL container across the package's integration
// tests; each test still gets its own database.
func TestMain(m *testing.M) { os.Exit(testhelpers.RunMain(m)) }
