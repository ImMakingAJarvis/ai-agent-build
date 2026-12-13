// Package config carries the repo's embedded config files, so binaries
// can read them without a mounted path.
package config

import _ "embed"

// FactsYAML is config/facts.yaml (see specs/facts.md).
//
//go:embed facts.yaml
var FactsYAML []byte
