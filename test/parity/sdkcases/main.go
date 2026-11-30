// Command sdkcases writes the corpus's GraphQL reads, expanded against a
// target, for the @directus/sdk check (studio/tests/sdk/check.ts).
//
//	go run ./test/parity/sdkcases -target directus -url http://127.0.0.1:18055 > cases.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"tsuzuri/test/parity/paritykit"
)

func main() {
	target := flag.String("target", "directus", "directus or tsuzuri")
	base := flag.String("url", "http://127.0.0.1:18055", "target base URL")
	flag.Parse()
	cases, err := paritykit.SDKCases(*target, *base, "test/parity/corpus.json", "test/parity/golden/directus")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(cases)
}
