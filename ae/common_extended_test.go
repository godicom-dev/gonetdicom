package ae_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/pdu"
)

// storageCommitment is the pairing this sub-item exists for: a storage SOP
// Class used under the Storage Commitment Push Model Service Class.
var storageCommitment = pdu.CommonExtendedNegotiation{
	SOPClassUID:     "1.2.840.10008.5.1.4.1.1.88.22",
	ServiceClassUID: "1.2.840.10008.1.20.1",
	RelatedGeneralSOPClasses: []string{
		"1.2.840.10008.5.1.4.1.1.88.11",
	},
}

// Common extended negotiation travels one way (PS3.8 D.3.3.6): the requestor
// states it, and the acceptor records the decision locally. The hook is asked
// once per proposed class, the confirmed classes appear in the handler's
// AssocInfo, and the A-ASSOCIATE-AC carries none of them — pynetdicom's
// acceptor says the same ("no response items are allowed").
func TestCommonExtendedNegotiationDecidedLocallyOnly(t *testing.T) {
	t.Parallel()

	const declined = "1.2.840.10008.5.1.4.1.1.2"
	var calls atomic.Int32
	var seen map[string]pdu.CommonExtendedNegotiation
	addr := serveSCP(t, ae.ServerConfig{
		AETitle:                  "CEXT",
		AcceptedAbstractSyntaxes: []string{storageCommitment.SOPClassUID, declined},
		CommonExtendedNegotiation: func(ce pdu.CommonExtendedNegotiation) bool {
			calls.Add(1)
			return ce.SOPClassUID == storageCommitment.SOPClassUID
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	assoc, err := ae.Dial(ctx, ae.Config{
		AETitle: "CEXTSCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: storageCommitment.SOPClassUID, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
			{ID: 3, AbstractSyntax: declined, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
		CommonExtendedNegotiations: []pdu.CommonExtendedNegotiation{
			storageCommitment,
			{SOPClassUID: declined, ServiceClassUID: storageCommitment.ServiceClassUID},
		},
	}, addr, "CEXT")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = assoc.Close() }()

	if got := calls.Load(); got != 2 {
		t.Fatalf("hook called %d times, want once per proposed class", got)
	}
	// The requestor must not see the acceptor's decision in the AC.
	if got, ok := assoc.CommonExtendedNegotiation(storageCommitment.SOPClassUID); ok {
		t.Fatalf("requestor saw a common extended AC item: %+v", got)
	}
	_ = seen
}

// The decision is still readable where it matters: on the SCP, from AssocInfo.
func TestCommonExtendedNegotiationOnAssocInfo(t *testing.T) {
	t.Parallel()

	const declined = "1.2.840.10008.5.1.4.1.1.2"
	got := make(chan ae.AssocInfo, 1)
	addr := serveSCP(t, ae.ServerConfig{
		AETitle:                  "CEXTINFO",
		AcceptedAbstractSyntaxes: []string{pdu.VerificationSOPClass},
		CommonExtendedNegotiation: func(ce pdu.CommonExtendedNegotiation) bool {
			return ce.SOPClassUID == storageCommitment.SOPClassUID
		},
		Admit: func(_ context.Context, info ae.AssocInfo) (func(), error) {
			got <- info
			return nil, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The requestor has to propose the context the class is carried on, so the
	// service is exercised with the verification class and the statement is
	// about a class the association does not carry — the decision is still made.
	assoc, err := ae.Dial(ctx, ae.Config{
		AETitle: "CEXTSCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: pdu.VerificationSOPClass, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
		CommonExtendedNegotiations: []pdu.CommonExtendedNegotiation{
			storageCommitment,
			{SOPClassUID: declined, ServiceClassUID: storageCommitment.ServiceClassUID},
		},
	}, addr, "CEXTINFO")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = assoc.Close() }()
	select {
	case info := <-got:
		if len(info.CommonExtendedNegotiation) != 1 {
			t.Fatalf("confirmed %d classes, want 1: %v", len(info.CommonExtendedNegotiation), info.CommonExtendedNegotiation)
		}
		ce, ok := info.CommonExtendedNegotiation[storageCommitment.SOPClassUID]
		if !ok {
			t.Fatalf("accepted class missing from AssocInfo")
		}
		if ce.ServiceClassUID != storageCommitment.ServiceClassUID {
			t.Fatalf("service class = %q, want %q", ce.ServiceClassUID, storageCommitment.ServiceClassUID)
		}
		if _, ok := info.CommonExtendedNegotiation[declined]; ok {
			t.Fatalf("declined class present in AssocInfo")
		}
	case <-ctx.Done():
		t.Fatal("Admit never ran")
	}
}

// Silence is not a refusal: an SCP without the hook confirms nothing, sends
// nothing, and the association is still fully usable the plain DIMSE way.
func TestCommonExtendedNegotiationAbsentWithoutHook(t *testing.T) {
	t.Parallel()

	assoc := dialNegotiated(t, ae.ServerConfig{
		AcceptedAbstractSyntaxes: []string{storageCommitment.SOPClassUID, pdu.VerificationSOPClass},
	}, ae.Config{
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: storageCommitment.SOPClassUID, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
			{ID: 3, AbstractSyntax: pdu.VerificationSOPClass, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
		CommonExtendedNegotiations: []pdu.CommonExtendedNegotiation{storageCommitment},
	})

	if got, ok := assoc.CommonExtendedNegotiation(storageCommitment.SOPClassUID); ok {
		t.Fatalf("unexpected answer %+v", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := assoc.CEcho(ctx); err != nil {
		t.Fatalf("association unusable after an unanswered common extended negotiation: %v", err)
	}
}

// Nothing proposed means the hook is never called.
func TestCommonExtendedNegotiationAbsentWhenNotProposed(t *testing.T) {
	t.Parallel()

	dialNegotiated(t, ae.ServerConfig{
		CommonExtendedNegotiation: func(pdu.CommonExtendedNegotiation) bool {
			t.Error("hook called with nothing proposed")
			return true
		},
	}, ae.Config{})
}

// The hook is application code running on the association's goroutine before
// any DIMSE message is read, so a panic in it has to cost exactly what a panic
// in a handler costs: one association, not the process. Anything else would let
// a bug in negotiation policy take the server down the first time a peer
// proposes the item.
func TestCommonExtendedNegotiationHookPanicCostsOneAssociation(t *testing.T) {
	t.Parallel()

	const aet = "CEXTPANIC"
	var calls atomic.Int32
	addr := serveSCP(t, ae.ServerConfig{
		AETitle:                  aet,
		AcceptedAbstractSyntaxes: []string{pdu.VerificationSOPClass},
		CommonExtendedNegotiation: func(pdu.CommonExtendedNegotiation) bool {
			if calls.Add(1) == 1 {
				panic("negotiation policy bug")
			}
			return true
		},
	})

	propose := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		assoc, err := ae.Dial(ctx, ae.Config{
			AETitle: "CEXTSCU",
			PresentationContexts: []ae.PresentationContext{{
				ID:               1,
				AbstractSyntax:   pdu.VerificationSOPClass,
				TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
			}},
			CommonExtendedNegotiations: []pdu.CommonExtendedNegotiation{storageCommitment},
		}, addr, aet)
		if err != nil {
			return err
		}
		defer func() { _ = assoc.Close() }()
		return assoc.CEcho(ctx)
	}

	if err := propose(); err == nil {
		t.Fatal("association with a panicking hook reported success")
	}
	if err := propose(); err != nil {
		t.Fatalf("the next association failed too, so the panic cost more than one: %v", err)
	}
}
