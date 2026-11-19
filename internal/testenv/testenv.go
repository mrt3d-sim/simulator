package testenv

import (
	"os"
	"path/filepath"
	"testing"
)

func moduleRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above working directory")
		}
		dir = parent
	}
}

func missing(t testing.TB, what, path string) {
	t.Helper()
	if os.Getenv("SIM_REQUIRE_PLATFORM") == "1" {
		t.Fatalf("%s not found at %s", what, path)
	}
	t.Skipf("%s not found at %s", what, path)
}

// PlatformDir returns the absolute path of the sibling ../platform clone.
func PlatformDir(t testing.TB) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(moduleRoot(t), "..", "platform"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		missing(t, "platform repo", dir)
	}
	return dir
}

// ContractsDir returns CONTRACTS_DIR if set, else <platform>/contracts.
func ContractsDir(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("CONTRACTS_DIR")
	if dir == "" {
		dir = filepath.Join(PlatformDir(t), "contracts")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		missing(t, "contracts dir", dir)
	}
	return dir
}
