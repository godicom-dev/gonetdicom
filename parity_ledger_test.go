package gonetdicom_test

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestParityLedgerNamesEveryPynetdicomTest makes PARITY.md's test table
// something the machine maintains. A test module added to pynetdicom fails
// here until the ledger classifies it, and a ledger entry for a module that no
// longer exists fails too — which is how the table stops drifting from the
// submodule it claims to describe.
func TestParityLedgerNamesEveryPynetdicomTest(t *testing.T) {
	t.Parallel()

	const dir = "pynetdicom/pynetdicom/tests"
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is not checked out (git submodule update --init)", dir)
	}
	if err != nil {
		t.Fatal(err)
	}

	src, err := os.ReadFile("PARITY.md")
	if err != nil {
		t.Fatal(err)
	}
	ledger := string(src)

	have := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "test_") || !strings.HasSuffix(name, ".py") {
			continue
		}
		have[name] = true
		if !strings.Contains(ledger, name) {
			t.Errorf("pynetdicom has tests/%s, PARITY.md does not name it: add it to the table with a verdict", name)
		}
	}

	named := regexp.MustCompile(`test_[a-z0-9_]+\.py`)
	for _, name := range named.FindAllString(ledger, -1) {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("PARITY.md names tests/%s, which pynetdicom does not have", name)
		}
	}
}
