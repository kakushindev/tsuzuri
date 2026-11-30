package access

import (
	"encoding/json"
	"os"
	"testing"
)

// TestFilterCases runs the vectors the studio's filter evaluator also runs
// (studio/src/lib/filter.test.ts), so form conditions and API enforcement
// agree.
func TestFilterCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/filter-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Filter map[string]any `json:"filter"`
		Item   map[string]any `json:"item"`
		Match  bool           `json:"match"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if _, got := Matches(c.Filter, c.Item); got != c.Match {
			t.Errorf("case %d %v on %v: got %v", i, c.Filter, c.Item, got)
		}
	}
}
