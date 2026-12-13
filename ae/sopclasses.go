package ae

import (
	"fmt"
	"slices"
)

// BuildContext mirrors pynetdicom's build_context: one presentation context
// for one abstract syntax, proposing the transfer syntaxes named (default:
// DefaultTransferSyntaxes).
//
// The context ID is left at zero for the association to assign (odd values
// from 1, in order), which is pynetdicom's rule.
func BuildContext(abstractSyntax string, transferSyntaxes ...string) PresentationContext {
	if len(transferSyntaxes) == 0 {
		transferSyntaxes = DefaultTransferSyntaxes
	}
	return PresentationContext{
		AbstractSyntax:   abstractSyntax,
		TransferSyntaxes: slices.Clone(transferSyntaxes),
	}
}

// Contexts builds one presentation context per abstract syntax, each
// proposing the transfer syntaxes named (default: DefaultTransferSyntaxes).
//
// Context IDs are left at zero, for the association to assign. Abstract
// syntaxes are not deduplicated — two contexts for one SOP Class are legal,
// and a peer may answer them separately.
//
// More than MaxPresentationContexts abstract syntaxes cannot be proposed in
// one association and return ErrPresentationContexts.
func Contexts(abstractSyntaxes []string, transferSyntaxes ...string) ([]PresentationContext, error) {
	if len(abstractSyntaxes) == 0 {
		return nil, fmt.Errorf("%w: none proposed", ErrPresentationContexts)
	}
	if len(abstractSyntaxes) > MaxPresentationContexts {
		return nil, fmt.Errorf("%w: %d proposed, an A-ASSOCIATE-RQ holds at most %d",
			ErrPresentationContexts, len(abstractSyntaxes), MaxPresentationContexts)
	}
	out := make([]PresentationContext, 0, len(abstractSyntaxes))
	for _, syntax := range abstractSyntaxes {
		out = append(out, BuildContext(syntax, transferSyntaxes...))
	}
	return out, nil
}

// Contexts returns the presentation contexts for the class's SOP Classes, in
// the class's order, with context IDs left for the association to assign.
func (c ServiceClass) Contexts(transferSyntaxes ...string) ([]PresentationContext, error) {
	return Contexts(c.SOPClasses(), transferSyntaxes...)
}

// StorageSOPClasses returns the curated Storage SOP Classes pynetdicom
// proposes in StoragePresentationContexts: 120 classes in common use plus
// retired ones still found in archives. It fits one A-ASSOCIATE-RQ.
//
// ServiceClassStorage.SOPClasses returns the full set (170), which does not
// fit an association request; use this list to propose storage as an SCU.
func StorageSOPClasses() []string { return slices.Clone(storageSOPClassUIDs) }

// MediaStorageSOPClasses returns pynetdicom's MediaStoragePresentationContexts:
// the Media Storage Directory Storage class (DICOMDIR) alone.
func MediaStorageSOPClasses() []string { return slices.Clone(mediaStorageSOPClassUIDs) }
