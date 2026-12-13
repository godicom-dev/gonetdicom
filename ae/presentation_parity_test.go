package ae_test

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/godicom-dev/gonetdicom/ae"
)

var (
	quotedLiteral = regexp.MustCompile(`"([^"]*)"`)
	uidLiteral    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)
)

// TestServiceClassListsMatchPynetdicom checks each service class's SOP Class
// list against the matching dict in the pynetdicom checkout. Those dicts are
// what pynetdicom's presentation.py builds its pre-built contexts from, so a
// class listed both here and there is one presentation context on each side.
//
// Source parsing rather than a Python run keeps this check available wherever
// the submodule is, the same way TestAllStorageSOPClassesMatchPynetdicom
// checks _STORAGE_CLASSES.
func TestServiceClassListsMatchPynetdicom(t *testing.T) {
	t.Parallel()

	src := readSubmodule(t, "../pynetdicom/pynetdicom/sop_class.py")

	cases := []struct {
		class ae.ServiceClass
		dict  string
	}{
		{ae.ServiceClassVerification, "_VERIFICATION_CLASSES"},
		{ae.ServiceClassQueryRetrieve, "_QR_CLASSES"},
		{ae.ServiceClassStorage, "_STORAGE_CLASSES"},
		{ae.ServiceClassApplicationEventLogging, "_APPLICATION_EVENT_CLASSES"},
		{ae.ServiceClassBasicWorklistManagement, "_BASIC_WORKLIST_CLASSES"},
		{ae.ServiceClassColorPaletteQueryRetrieve, "_COLOR_PALETTE_CLASSES"},
		{ae.ServiceClassDefinedProcedureProtocolQueryRetrieve, "_DEFINED_PROCEDURE_CLASSES"},
		{ae.ServiceClassDisplaySystemManagement, "_DISPLAY_SYSTEM_CLASSES"},
		{ae.ServiceClassHangingProtocolQueryRetrieve, "_HANGING_PROTOCOL_CLASSES"},
		{ae.ServiceClassImplantTemplateQueryRetrieve, "_IMPLANT_TEMPLATE_CLASSES"},
		{ae.ServiceClassInstanceAvailabilityNotification, "_INSTANCE_AVAILABILITY_CLASSES"},
		{ae.ServiceClassInventoryQueryRetrieve, "_INVENTORY_CLASSES"},
		{ae.ServiceClassMediaCreationManagement, "_MEDIA_CREATION_CLASSES"},
		{ae.ServiceClassNonPatientObjectStorage, "_NON_PATIENT_OBJECT_CLASSES"},
		{ae.ServiceClassPrintManagement, "_PRINT_MANAGEMENT_CLASSES"},
		{ae.ServiceClassProcedureStep, "_PROCEDURE_STEP_CLASSES"},
		{ae.ServiceClassProtocolApprovalQueryRetrieve, "_PROTOCOL_APPROVAL_CLASSES"},
		{ae.ServiceClassRelevantPatientInformationQuery, "_RELEVANT_PATIENT_QUERY_CLASSES"},
		{ae.ServiceClassRTMachineVerification, "_RT_MACHINE_VERIFICATION_CLASSES"},
		{ae.ServiceClassStorageCommitment, "_STORAGE_COMMITMENT_CLASSES"},
		{ae.ServiceClassSubstanceAdministrationQuery, "_SUBSTANCE_ADMINISTRATION_CLASSES"},
		{ae.ServiceClassUnifiedProcedureStep, "_UNIFIED_PROCEDURE_STEP_CLASSES"},
		// ServiceClassStorageManagement (InventoryCreation) has no pynetdicom
		// dict: pynetdicom's uid_to_service_class reaches it through the
		// inventory classes instead.
	}

	for _, tc := range cases {
		want := pythonUIDDict(t, src, tc.dict)
		got := tc.class.SOPClasses()
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s (%s): %d classes, pynetdicom has %d; only here %v; only there %v",
				tc.class, tc.dict, len(got), len(want),
				onlyIn(got, want), onlyIn(want, got))
		}
	}
}

// TestStorageListsMatchPynetdicom checks the two lists generated from
// presentation.py. Both have no service-class entry: the curated storage
// subset and the Media Storage Directory class.
func TestStorageListsMatchPynetdicom(t *testing.T) {
	t.Parallel()

	presentationSrc := readSubmodule(t, "../pynetdicom/pynetdicom/presentation.py")
	if got, want := ae.StorageSOPClasses(), pythonUIDList(t, presentationSrc, "_storage"); !slices.Equal(got, want) {
		t.Errorf("StorageSOPClasses: %d classes, pynetdicom's _storage has %d; only here %v; only there %v",
			len(got), len(want), onlyIn(got, want), onlyIn(want, got))
	}

	classSrc := readSubmodule(t, "../pynetdicom/pynetdicom/sop_class.py")
	if got, want := ae.MediaStorageSOPClasses(), pythonUIDDict(t, classSrc, "_MEDIA_STORAGE_CLASSES"); !slices.Equal(got, want) {
		t.Errorf("MediaStorageSOPClasses: got %v, want %v", got, want)
	}
}

func readSubmodule(t *testing.T, path string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is not checked out (git submodule update --init)", path)
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

// pythonUIDDict returns the UIDs of a dict literal in pynetdicom's source.
// Entries are “"KEY": "VALUE",“ with either side possibly being the UID, so
// each pair is classified by shape rather than by position.
func pythonUIDDict(t *testing.T, src, name string) []string {
	t.Helper()
	body := pythonBlock(t, src, name, "{", "}")
	var uids []string
	pending := ""
	for _, m := range quotedLiteral.FindAllStringSubmatch(body, -1) {
		v := m[1]
		if pending == "" {
			pending = v
			continue
		}
		switch {
		case uidLiteral.MatchString(pending):
			uids = append(uids, pending)
		case uidLiteral.MatchString(v):
			uids = append(uids, v)
		}
		pending = ""
	}
	slices.Sort(uids)
	return uids
}

// pythonUIDList returns the UID literals of a list literal in pynetdicom's
// source (presentation.py's _storage).
func pythonUIDList(t *testing.T, src, name string) []string {
	t.Helper()
	body := pythonBlock(t, src, name, "[", "]")
	var uids []string
	for _, m := range quotedLiteral.FindAllStringSubmatch(body, -1) {
		if uidLiteral.MatchString(m[1]) {
			uids = append(uids, m[1])
		}
	}
	slices.Sort(uids)
	return uids
}

func pythonBlock(t *testing.T, src, name, open, close string) string {
	t.Helper()
	marker := "\n" + name + " = " + open
	start := strings.Index(src, marker)
	if start < 0 {
		t.Fatalf("%s not found: pynetdicom's source changed shape", name)
	}
	body := src[start+len(marker):]
	end := strings.Index(body, "\n"+close)
	if end < 0 {
		t.Fatalf("%s has no closing %s", name, close)
	}
	return body[:end]
}

// onlyIn reports the entries of a that b lacks, for failure messages.
func onlyIn(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}
