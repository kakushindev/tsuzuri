package api

import (
	"runtime"
	"testing"
)

// Transforms are bounded by the CPUs the process may use (GOMAXPROCS
// follows the container's CPU limit), not the node's cores, unless
// ASSETS_TRANSFORM_CONCURRENCY sets the bound.
func TestTransformSlots(t *testing.T) {
	if n := cap((&App{}).transformSlots()); n != runtime.GOMAXPROCS(0) {
		t.Errorf("default slots: %d, want GOMAXPROCS %d", n, runtime.GOMAXPROCS(0))
	}
	a := &App{Files: FilesConfig{TransformConcurrency: 2}}
	if n := cap(a.transformSlots()); n != 2 {
		t.Errorf("configured slots: %d", n)
	}
	if a.transformSlots() != a.transformSlots() {
		t.Error("slots must be shared by every request")
	}
}
