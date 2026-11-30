// Command record runs the parity corpus against a seeded reference CMS
// instance and writes one normalized golden file per request to
// test/parity/golden/reference. Run it against a freshly seeded instance:
// write cases change state.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"

	"tsuzuri/test/parity/paritykit"
)

func main() {
	base := flag.String("url", "http://127.0.0.1:18055", "reference CMS base URL")
	corpus := flag.String("corpus", "test/parity/corpus.json", "corpus file")
	out := flag.String("out", "test/parity/golden/reference", "output directory")
	flag.Parse()
	log.SetFlags(0)

	reqs, err := paritykit.LoadCorpus(*corpus)
	if err != nil {
		log.Fatal(err)
	}
	adminID := lookupAdminID(*base)
	resolve := paritykit.SlugResolver(*base)

	if err := os.RemoveAll(*out); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	statuses := map[int]int{}
	for _, r := range reqs {
		u, err := r.URL(*base, resolve)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		body, err := r.BodyJSON(resolve)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		status, raw, err := paritykit.Do(r.Method, u, body, r.As)
		if err != nil {
			log.Fatalf("%s: %v", r.Key, err)
		}
		data, meta, codes := paritykit.Normalize(status, raw, adminID, r.Group == "write")
		g := paritykit.Golden{Key: r.Key, Method: r.Method, URL: strings.TrimPrefix(u, *base), As: r.As, Status: status, Data: data, Meta: meta, Errors: codes}
		b, _ := json.MarshalIndent(g, "", "  ")
		if err := os.WriteFile(filepath.Join(*out, r.Key+".json"), append(b, '\n'), 0o644); err != nil {
			log.Fatal(err)
		}
		statuses[status]++
	}
	log.Printf("recorded %d requests; statuses %v", len(reqs), statuses)
}

func lookupAdminID(base string) string {
	status, body, err := paritykit.Do("GET", base+"/users/me?fields=id", nil, "admin")
	if err != nil || status != 200 {
		log.Fatalf("admin lookup: %d %v %s", status, err, body)
	}
	var r struct{ Data struct{ ID string } }
	_ = json.Unmarshal(body, &r)
	return r.Data.ID
}
