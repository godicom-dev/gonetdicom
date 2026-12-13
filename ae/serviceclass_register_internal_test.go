package ae

import (
	"slices"
	"testing"
)

// These tests are internal: RegisterSOPClass changes process-wide state, and
// the unexported unregisterSOPClass is how each test puts the table back.

func TestRegisterSOPClass(t *testing.T) {
	const u = "1.2.826.0.1.3680043.10.541.99.1"

	if got := ServiceClassOf(u); got != ServiceClassUnknown {
		t.Fatalf("before registration ServiceClassOf(%s) = %s, want Unknown", u, got)
	}
	before := len(ServiceClassStorage.SOPClasses())

	if err := RegisterSOPClass(u, ServiceClassStorage); err != nil {
		t.Fatalf("RegisterSOPClass: %v", err)
	}
	t.Cleanup(func() { unregisterSOPClass(u) })

	if got := ServiceClassOf(u); got != ServiceClassStorage {
		t.Errorf("ServiceClassOf = %s, want Storage", got)
	}
	if got := ServiceClassStorage.SOPClasses(); len(got) != before+1 || !slices.Contains(got, u) {
		t.Errorf("SOPClasses did not gain %s (len %d, want %d)", u, len(got), before+1)
	}
	if !ServiceClassStorage.Has(u) {
		t.Error("Has reports false for a registered class")
	}

	// The same mapping again is a no-op, not a second entry.
	if err := RegisterSOPClass(u, ServiceClassStorage); err != nil {
		t.Errorf("re-registering the same mapping: %v", err)
	}
	if got := len(ServiceClassStorage.SOPClasses()); got != before+1 {
		t.Errorf("re-registration changed the list: len %d, want %d", got, before+1)
	}
}

func TestRegisterSOPClassRefusals(t *testing.T) {
	const u = "1.2.826.0.1.3680043.10.541.99.2"

	if err := RegisterSOPClass("", ServiceClassStorage); err == nil {
		t.Error("an empty UID was accepted")
	}
	if err := RegisterSOPClass(u, ServiceClassUnknown); err == nil {
		t.Error("ServiceClassUnknown was accepted as a target")
	}

	if err := RegisterSOPClass(u, ServiceClassStorage); err != nil {
		t.Fatalf("RegisterSOPClass: %v", err)
	}
	t.Cleanup(func() { unregisterSOPClass(u) })

	if err := RegisterSOPClass(u, ServiceClassPrintManagement); err == nil {
		t.Error("a UID was remapped to a second class")
	}
	if err := RegisterSOPClass(u, ServiceClassStorage); err != nil {
		t.Errorf("same mapping refused: %v", err)
	}
}

func TestRegisterSOPClassOutsideTheStandardConstants(t *testing.T) {
	const u = "1.2.826.0.1.3680043.10.541.99.3"
	const custom = ServiceClass("VendorStorage")

	if err := RegisterSOPClass(u, custom); err != nil {
		t.Fatalf("RegisterSOPClass: %v", err)
	}
	t.Cleanup(func() { unregisterSOPClass(u) })

	if got := custom.SOPClasses(); !slices.Contains(got, u) {
		t.Errorf("SOPClasses did not gain %s", u)
	}
	if slices.Contains(ServiceClasses(), custom) {
		t.Error("ServiceClasses lists a class that is not a standard one")
	}
	// A class with no status table answers the general set, like pynetdicom's
	// base ServiceClass.
	if !custom.HasStatus("", 0x0000) {
		t.Error("Success is not in the general status set a custom class falls back to")
	}
}
