package ae_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
	"github.com/godicom-dev/gonetdicom/pdu"
)

func TestServeCStoreSCP(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var got atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "STORESCP",
			AcceptedAbstractSyntaxes: []string{secondaryCaptureSOPClass},
			OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
				if ev.AffectedSOPInstanceUID == "1.2.3.4.5" && ev.FileMeta != nil {
					if ds, err := ev.Decode(); err == nil && ds != nil {
						got.Add(1)
					}
				}
				return dimse.StatusSuccess
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "STORESCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 3, AbstractSyntax: secondaryCaptureSOPClass, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
	}, ln.Addr().String(), "STORESCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	res, err := assoc.CStore(dialCtx, ae.StoreRequest{
		AffectedSOPClassUID:    secondaryCaptureSOPClass,
		AffectedSOPInstanceUID: "1.2.3.4.5",
		Dataset:                goldenStoreDataset(),
	})
	if err != nil {
		t.Fatalf("C-STORE: %v", err)
	}
	if res.Status != dimse.StatusSuccess {
		t.Fatalf("status 0x%04x", res.Status)
	}
	if err := assoc.Release(dialCtx); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got.Load() != 1 {
		t.Fatalf("handler calls: %d", got.Load())
	}
	cancel()
	<-errCh
}

func TestServeCStoreSCPAcceptAllStorage(t *testing.T) {
	t.Parallel()

	const ctSOPClass = string(uid.CTImageStorage)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var got atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "STORESCP",
			AcceptedAbstractSyntaxes: ae.AllStorageSOPClasses,
			OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
				if ev.AffectedSOPClassUID == ctSOPClass &&
					ev.TransferSyntax == pdu.ImplicitVRLittleEndian {
					if ds, err := ev.Decode(); err == nil && ds != nil {
						got.Add(1)
					}
				}
				return dimse.StatusSuccess
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "STORESCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: ctSOPClass, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
	}, ln.Addr().String(), "STORESCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	res, err := assoc.CStore(dialCtx, ae.StoreRequest{
		AffectedSOPClassUID:    ctSOPClass,
		AffectedSOPInstanceUID: "1.2.3.4.5.ct",
		Dataset:                goldenStoreDataset(),
	})
	if err != nil {
		t.Fatalf("C-STORE: %v", err)
	}
	if res.Status != dimse.StatusSuccess {
		t.Fatalf("status 0x%04x", res.Status)
	}
	if err := assoc.Release(dialCtx); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got.Load() != 1 {
		t.Fatalf("handler calls: %d", got.Load())
	}
	cancel()
	<-errCh
}

func TestServeCStoreSCPWildcardAbstractSyntax(t *testing.T) {
	t.Parallel()

	const privateSOP = "1.2.3.4.5.999"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "STORESCP",
			AcceptedAbstractSyntaxes: []string{"*"},
			OnCStore: func(_ context.Context, _ ae.StoreEvent) uint16 {
				return dimse.StatusSuccess
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "STORESCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: privateSOP, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
	}, ln.Addr().String(), "STORESCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	res, err := assoc.CStore(dialCtx, ae.StoreRequest{
		AffectedSOPClassUID:    privateSOP,
		AffectedSOPInstanceUID: "1.2.3.4.5.priv",
		Dataset:                goldenStoreDataset(),
	})
	if err != nil {
		t.Fatalf("C-STORE: %v", err)
	}
	if res.Status != dimse.StatusSuccess {
		t.Fatalf("status 0x%04x", res.Status)
	}
	_ = assoc.Release(dialCtx)
	cancel()
	<-errCh
}

func TestAllStorageSOPClassesIncludesCT(t *testing.T) {
	t.Parallel()
	const ct = string(uid.CTImageStorage)
	for _, sopClass := range ae.AllStorageSOPClasses {
		if sopClass == ct {
			return
		}
	}
	t.Fatalf("CT Image Storage %s missing from AllStorageSOPClasses (len=%d)", ct, len(ae.AllStorageSOPClasses))
}

// The handler owns decode failures: StoreEvent.Decode reports the error and
// the handler picks the status, which the SCP sends back unchanged. Nothing
// in the framework hides an undecodable store (issue #52).
func TestServeCStoreSCPDecodeFailureStatus(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var decodeErr atomic.Pointer[error]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "STORESCP",
			AcceptedAbstractSyntaxes: []string{secondaryCaptureSOPClass},
			OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
				_, err := ev.Decode()
				decodeErr.Store(&err)
				return 0xC211 // cannot understand
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "STORESCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: secondaryCaptureSOPClass, TransferSyntaxes: []string{string(uid.DeflatedExplicitVRLittleEndian)}},
		},
	}, ln.Addr().String(), "STORESCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// Bytes that are not a deflated bitstream: valid on the wire,
	// undecodable as a dataset.
	res, err := assoc.CStore(dialCtx, ae.StoreRequest{
		AffectedSOPClassUID:    secondaryCaptureSOPClass,
		AffectedSOPInstanceUID: "1.2.3.4.5.bad",
		Dataset:                []byte{0xde, 0xad, 0xbe, 0xef, 0xde, 0xad, 0xbe, 0xef},
	})
	if err != nil {
		t.Fatalf("C-STORE: %v", err)
	}
	if res.Status != 0xC211 {
		t.Fatalf("status 0x%04x, want 0xC211 from the handler", res.Status)
	}
	if perr := decodeErr.Load(); perr == nil || *perr == nil {
		t.Fatal("handler did not see a decode error")
	}
	if err := assoc.Release(dialCtx); err != nil {
		t.Fatalf("release: %v", err)
	}
	cancel()
	<-errCh
}

// The application stores only datasets it can decode completely. A rejected
// store must leave the association ready for the next instance.
func TestServeCStoreSCPRejectsIncompleteDataset(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var stored atomic.Int32
	go func() {
		done <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "STORESCP",
			AcceptedAbstractSyntaxes: []string{secondaryCaptureSOPClass},
			OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
				if _, err := ev.Decode(); err != nil {
					return 0xC211
				}
				stored.Add(1)
				return dimse.StatusSuccess
			},
		})
	}()
	t.Cleanup(func() { cancel(); ln.Close(); <-done })
	assoc, err := ae.Dial(ctx, ae.Config{
		AETitle: "STORESCU",
		PresentationContexts: []ae.PresentationContext{
			{ID: 1, AbstractSyntax: secondaryCaptureSOPClass, TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
		},
	}, ln.Addr().String(), "STORESCP")
	if err != nil {
		t.Fatal(err)
	}
	valid := goldenStoreDataset()
	for _, tc := range []struct {
		name    string
		dataset []byte
		status  uint16
		stored  int32
	}{
		{"incomplete", valid[:len(valid)-2], 0xC211, 0},
		{"complete", valid, dimse.StatusSuccess, 1},
	} {
		rsp, err := assoc.CStore(ctx, ae.StoreRequest{
			AffectedSOPClassUID:    secondaryCaptureSOPClass,
			AffectedSOPInstanceUID: "1.2.3.4.5",
			Dataset:                tc.dataset,
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if rsp.Status != tc.status || stored.Load() != tc.stored {
			t.Fatalf("%s: status 0x%04x, stored %d; want 0x%04x, %d", tc.name, rsp.Status, stored.Load(), tc.status, tc.stored)
		}
	}
	if err := assoc.Release(ctx); err != nil {
		t.Fatal(err)
	}
}
