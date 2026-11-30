package contracts

import (
	_ "embed"
	"slices"
)

//go:embed live.json
var live []byte

// Live returns a copy of the implemented API contract. The runtime serves it
// filtered to the operations and components visible to each caller.
func Live() []byte { return slices.Clone(live) }
