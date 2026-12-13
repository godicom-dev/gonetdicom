package ae_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
)

func TestBuildContextUsesDefaults(t *testing.T) {
	t.Parallel()

	pc := ae.BuildContext("1.2.3")
	if pc.ID != 0 {
		t.Errorf("ID = %d, want 0 (assigned by the association)", pc.ID)
	}
	if !slices.Equal(pc.TransferSyntaxes, ae.DefaultTransferSyntaxes) {
		t.Errorf("transfer syntaxes %v, want the defaults %v",
			pc.TransferSyntaxes, ae.DefaultTransferSyntaxes)
	}
}

func TestContextsLeavesIDsForTheAssociation(t *testing.T) {
	t.Parallel()

	contexts, err := ae.Contexts([]string{"1.2.3.1", "1.2.3.2", "1.2.3.3"})
	if err != nil {
		t.Fatalf("Contexts: %v", err)
	}
	if len(contexts) != 3 {
		t.Fatalf("got %d contexts, want 3", len(contexts))
	}
	for i, pc := range contexts {
		if pc.ID != 0 {
			t.Errorf("context %d has ID %d, want 0", i, pc.ID)
		}
	}
}

func TestContextsGivesEachContextItsOwnTransferSyntaxes(t *testing.T) {
	t.Parallel()

	contexts, err := ae.Contexts([]string{"1.2.3.1", "1.2.3.2"})
	if err != nil {
		t.Fatalf("Contexts: %v", err)
	}
	contexts[0].TransferSyntaxes[0] = "mutated"
	if contexts[1].TransferSyntaxes[0] == "mutated" {
		t.Fatal("the two contexts share one transfer-syntax slice")
	}
	if ae.DefaultTransferSyntaxes[0] == "mutated" {
		t.Fatal("a caller's write reached DefaultTransferSyntaxes")
	}
}

func TestContextsUsesNamedTransferSyntaxes(t *testing.T) {
	t.Parallel()

	contexts, err := ae.Contexts(ae.ServiceClassVerification.SOPClasses(), "1.2.840.10008.1.2.1")
	if err != nil {
		t.Fatalf("Contexts: %v", err)
	}
	if want := []string{"1.2.840.10008.1.2.1"}; !slices.Equal(contexts[0].TransferSyntaxes, want) {
		t.Errorf("transfer syntaxes %v, want %v", contexts[0].TransferSyntaxes, want)
	}
}

func TestContextsRejectsEmptyAndTooMany(t *testing.T) {
	t.Parallel()

	if _, err := ae.Contexts(nil); !errors.Is(err, ae.ErrPresentationContexts) {
		t.Errorf("Contexts(nil) error = %v, want ErrPresentationContexts", err)
	}

	syntaxes := make([]string, ae.MaxPresentationContexts+1)
	for i := range syntaxes {
		syntaxes[i] = "1.2.3." + string(rune('a'+i%26))
	}
	if _, err := ae.Contexts(syntaxes); !errors.Is(err, ae.ErrPresentationContexts) {
		t.Errorf("Contexts(%d syntaxes) error = %v, want ErrPresentationContexts",
			len(syntaxes), err)
	}
}

func TestServiceClassContexts(t *testing.T) {
	t.Parallel()

	classes := ae.ServiceClassPrintManagement.SOPClasses()
	contexts, err := ae.ServiceClassPrintManagement.Contexts()
	if err != nil {
		t.Fatalf("PrintManagement.Contexts: %v", err)
	}
	if len(contexts) != len(classes) {
		t.Fatalf("got %d contexts, want one per class (%d)", len(contexts), len(classes))
	}
	for i, pc := range contexts {
		if pc.AbstractSyntax != classes[i] {
			t.Errorf("context %d is %s, want %s", i, pc.AbstractSyntax, classes[i])
		}
	}
}

func TestStorageSOPClasses(t *testing.T) {
	t.Parallel()

	got := ae.StorageSOPClasses()
	if len(got) != 120 {
		t.Errorf("%d classes, want 120", len(got))
	}
	if !slices.Contains(got, string(uid.CTImageStorage)) {
		t.Errorf("missing %s", uid.CTImageStorage)
	}
	if len(got) > ae.MaxPresentationContexts {
		t.Errorf("%d classes do not fit one A-ASSOCIATE-RQ", len(got))
	}
	got[0] = "mutated"
	if ae.StorageSOPClasses()[0] == "mutated" {
		t.Fatal("the caller's write reached the package's own slice")
	}
}

func TestMediaStorageSOPClasses(t *testing.T) {
	t.Parallel()

	got := ae.MediaStorageSOPClasses()
	if want := []string{"1.2.840.10008.1.3.10"}; !slices.Equal(got, want) {
		t.Errorf("MediaStorageSOPClasses() = %v, want %v", got, want)
	}
}
