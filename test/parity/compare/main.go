// Command compare replays the parity corpus against a target system and
// compares each response's data with the recorded reference golden, field by
// field, then writes a compatibility matrix.
//
//	go run ./test/parity/compare -target tsuzuri -url http://127.0.0.1:8080
//	go run ./test/parity/compare -target reference  # self-check of the harness
//
// For Tsuzuri, paths get the /api/v1 prefix, `data` is read from the
// {meta, data, error} envelope, and documented differences (PRD API-8) are
// classified separately from regressions. Run against a freshly seeded
// target: write cases change state. -tokens maps identity names to bearer
// tokens when the target's tokens differ from the reference fixture's.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"tsuzuri/test/parity/paritykit"
)

func main() {
	target := flag.String("target", "tsuzuri", "tsuzuri or reference")
	base := flag.String("url", "", "target base URL (default per target)")
	corpus := flag.String("corpus", "test/parity/corpus.json", "corpus file")
	golden := flag.String("golden", "test/parity/golden/reference", "golden directory")
	tokens := flag.String("tokens", "", "JSON file mapping identity names to tokens")
	matrix := flag.String("matrix", "", "write the compatibility matrix (Markdown) here")
	flag.Parse()
	log.SetFlags(0)
	if *base == "" {
		*base = map[string]string{"tsuzuri": "http://127.0.0.1:8080", "reference": "http://127.0.0.1:18055"}[*target]
	}
	if *tokens != "" {
		raw, err := os.ReadFile(*tokens)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(raw, &paritykit.Tokens); err != nil {
			log.Fatal(err)
		}
	}
	rows, err := paritykit.Compare(*target, *base, *corpus, *golden)
	if err != nil {
		log.Fatal(err)
	}
	counts := paritykit.Count(rows)
	for _, rw := range rows {
		if rw.Verdict == string(paritykit.Mismatch) {
			fmt.Printf("MISMATCH %-55s %s\n", rw.Key, rw.Detail)
		}
	}
	fmt.Printf("%d requests: %d match, %d documented differences, %d mismatches\n", len(rows), counts[paritykit.Match], counts[paritykit.Documented], counts[paritykit.Mismatch])
	if *matrix != "" {
		if err := paritykit.WriteMatrix(*matrix, *target, rows); err != nil {
			log.Fatal(err)
		}
	}
	if counts[paritykit.Mismatch] > 0 {
		os.Exit(1)
	}
}
