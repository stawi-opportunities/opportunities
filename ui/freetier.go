// Package ui exposes the site's shared data files to the Go services, so the
// server and the UI read the same file instead of two copies.
package ui

import _ "embed"

// FreeTierJSON is ui/data/free_tier.json: what a signed-in user who has not
// paid gets. Hugo reads it as hugo.Data.free_tier, the app imports it
// (ui/design/brand.ts), and pkg/freetier parses it for the server.
//
//go:embed data/free_tier.json
var FreeTierJSON []byte

// PlansJSON is ui/data/plans.json: the plan names and prices the public
// pages show (pricing cards, Product JSON-LD, FAQ). pkg/billing tests that
// it agrees with the charged catalog.
//
//go:embed data/plans.json
var PlansJSON []byte
