package db

import "testing"

func TestLatestMatchesNewestFile(t *testing.T) {
	if got := Latest(); got != 11 {
		t.Fatalf("Latest() = %d; update this test when adding a migration", got)
	}
}
