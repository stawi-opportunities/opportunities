package recipe

import "github.com/stawi-opportunities/opportunities/pkg/domain"

func init() {
	// repair_mojibake reverses UTF-8 text a feed decoded as Latin-1 and
	// encoded again ("Weâ€™re" → "We’re"; domain.RepairMojibake). RemoteOK's
	// API serves most of its descriptions like this.
	transformRegistry["repair_mojibake"] = func(s string, _ transformCtx) (string, error) {
		return domain.RepairMojibake(s), nil
	}
}
