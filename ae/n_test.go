package ae_test

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
	"github.com/godicom-dev/gonetdicom/pdu"
)

// An example N-* SOP Class: Basic Grayscale Print Management Meta. The UID was
// written out here with a comment calling it Basic Film Session, which is a
// different SOP Class (1.2.840.10008.5.1.1.1) — the kind of drift a name kept in
// a comment invites and a named constant cannot have.
const printManagementSOPClass = string(uid.BasicGrayscalePrintManagementMeta)

func TestNGetSetCreateDeleteRoundtrip(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sopInstance := "1.2.3.4.5"
	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle:                  "NSCP",
			AcceptedAbstractSyntaxes: []string{printManagementSOPClass},
			OnNGet: func(_ context.Context, req ae.NGetRequest) ae.NGetResult {
				if req.RequestedSOPInstanceUID != sopInstance {
					t.Errorf("get instance=%q", req.RequestedSOPInstanceUID)
				}
				ds := godicom.NewDataset()
				ds.Set(godicom.NewDataElement(godicom.MustTag("PatientName"), godicom.VRPN, "DOE^JOHN"))
				return ae.NGetResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.RequestedSOPClassUID,
					AffectedSOPInstanceUID: req.RequestedSOPInstanceUID,
					AttributeListData:      ds,
				}
			},
			OnNSet: func(_ context.Context, req ae.SetRequest) ae.SetResult {
				if req.ModificationListData == nil {
					t.Error("missing modification list")
				}
				return ae.SetResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.RequestedSOPClassUID,
					AffectedSOPInstanceUID: req.RequestedSOPInstanceUID,
					AttributeListData:      req.ModificationListData,
				}
			},
			OnNCreate: func(_ context.Context, req ae.CreateRequest) ae.CreateResult {
				instanceUID := req.AffectedSOPInstanceUID
				if instanceUID == "" {
					instanceUID = sopInstance
				}
				return ae.CreateResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.AffectedSOPClassUID,
					AffectedSOPInstanceUID: instanceUID,
					AttributeListData:      req.AttributeListData,
				}
			},
			OnNDelete: func(_ context.Context, req ae.DeleteRequest) ae.DeleteResult {
				return ae.DeleteResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.RequestedSOPClassUID,
					AffectedSOPInstanceUID: req.RequestedSOPInstanceUID,
				}
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "NSCU",
		PresentationContexts: []ae.PresentationContext{{
			ID:               1,
			AbstractSyntax:   printManagementSOPClass,
			TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
		}},
	}, ln.Addr().String(), "NSCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	getRes, err := assoc.NGet(dialCtx, ae.NGetRequest{
		RequestedSOPClassUID:    printManagementSOPClass,
		RequestedSOPInstanceUID: sopInstance,
		AttributeIdentifierList: []dimse.Tag{0x00100010},
	})
	if err != nil {
		t.Fatalf("N-GET: %v", err)
	}
	if getRes.Status != dimse.StatusSuccess || getRes.AttributeListData == nil {
		t.Fatalf("get: %+v", getRes)
	}

	mod := godicom.NewDataset()
	mod.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "P001"))
	setRes, err := assoc.NSet(dialCtx, ae.SetRequest{
		RequestedSOPClassUID:    printManagementSOPClass,
		RequestedSOPInstanceUID: sopInstance,
		ModificationListData:    mod,
	})
	if err != nil {
		t.Fatalf("N-SET: %v", err)
	}
	if setRes.Status != dimse.StatusSuccess {
		t.Fatalf("set status 0x%04x", setRes.Status)
	}

	createRes, err := assoc.NCreate(dialCtx, ae.CreateRequest{
		AffectedSOPClassUID:    printManagementSOPClass,
		AffectedSOPInstanceUID: sopInstance,
		AttributeListData:      mod,
	})
	if err != nil {
		t.Fatalf("N-CREATE: %v", err)
	}
	if createRes.Status != dimse.StatusSuccess || createRes.AffectedSOPInstanceUID != sopInstance {
		t.Fatalf("create: %+v", createRes)
	}

	delRes, err := assoc.NDelete(dialCtx, ae.DeleteRequest{
		RequestedSOPClassUID:    printManagementSOPClass,
		RequestedSOPInstanceUID: sopInstance,
	})
	if err != nil {
		t.Fatalf("N-DELETE: %v", err)
	}
	if delRes.Status != dimse.StatusSuccess {
		t.Fatalf("delete status 0x%04x", delRes.Status)
	}

	if err := assoc.Release(dialCtx); err != nil {
		t.Fatalf("release: %v", err)
	}
	cancel()
	<-errCh
}

// TestNMetaSOPClass is the Basic Print Management shape: the association
// negotiates the meta SOP Class as its presentation context, while the N-*
// commands name the concrete SOP Classes. Real print SCPs require this
// (dcm4che spells it ncreate(asClass, sopClass, ...), pynetdicom meta_uid).
func TestNMetaSOPClass(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var got []string
	record := func(classUID string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, classUID)
	}

	instance := godicom.NewDataset()
	instance.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "P1"))

	errCh := make(chan error, 1)
	go func() {
		errCh <- ae.Serve(ctx, ln, ae.ServerConfig{
			AETitle: "PRINTSCP",
			// The meta class is what the association negotiates; the concrete
			// classes are what the N-* commands name.
			AcceptedAbstractSyntaxes: []string{
				printManagementSOPClass,
				string(uid.BasicFilmSession),
				string(uid.BasicFilmBox),
				string(uid.BasicGrayscaleImageBox),
			},
			OnNCreate: func(_ context.Context, req ae.CreateRequest) ae.CreateResult {
				record(req.AffectedSOPClassUID)
				return ae.CreateResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.AffectedSOPClassUID,
					AffectedSOPInstanceUID: "1.2.3.4.5",
					AttributeListData:      instance,
				}
			},
			OnNSet: func(_ context.Context, req ae.SetRequest) ae.SetResult {
				record(req.RequestedSOPClassUID)
				return ae.SetResult{
					Status:                 dimse.StatusSuccess,
					AffectedSOPClassUID:    req.RequestedSOPClassUID,
					AffectedSOPInstanceUID: req.RequestedSOPInstanceUID,
				}
			},
			OnNAction: func(_ context.Context, req ae.ActionRequest) (ae.ActionResult, *ae.EventReportRequest) {
				record(req.RequestedSOPClassUID)
				return ae.ActionResult{Status: dimse.StatusSuccess, ActionTypeID: req.ActionTypeID}, nil
			},
			OnNDelete: func(_ context.Context, req ae.DeleteRequest) ae.DeleteResult {
				record(req.RequestedSOPClassUID)
				return ae.DeleteResult{Status: dimse.StatusSuccess}
			},
		})
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "PRINTSCU",
		PresentationContexts: []ae.PresentationContext{{
			ID:               1,
			AbstractSyntax:   printManagementSOPClass,
			TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
		}},
	}, ln.Addr().String(), "PRINTSCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer assoc.Release(dialCtx)

	filmSession := string(uid.BasicFilmSession)
	filmBox := string(uid.BasicFilmBox)
	imageBox := string(uid.BasicGrayscaleImageBox)

	createRes, err := assoc.NCreate(dialCtx, ae.CreateRequest{
		AffectedSOPClassUID: filmSession,
		MetaSOPClassUID:     printManagementSOPClass,
		AttributeListData:   godicom.NewDataset(),
	})
	if err != nil {
		t.Fatalf("N-CREATE: %v", err)
	}
	if createRes.Status != dimse.StatusSuccess || createRes.AffectedSOPInstanceUID != "1.2.3.4.5" {
		t.Fatalf("create: %+v", createRes)
	}

	if _, err := assoc.NSet(dialCtx, ae.SetRequest{
		RequestedSOPClassUID:    imageBox,
		MetaSOPClassUID:         printManagementSOPClass,
		RequestedSOPInstanceUID: "1.2.3.4.5",
		ModificationListData:    godicom.NewDataset(),
	}); err != nil {
		t.Fatalf("N-SET: %v", err)
	}

	if _, err := assoc.NAction(dialCtx, ae.ActionRequest{
		RequestedSOPClassUID:    filmBox,
		MetaSOPClassUID:         printManagementSOPClass,
		RequestedSOPInstanceUID: "1.2.3.4.5",
		ActionTypeID:            1,
	}); err != nil {
		t.Fatalf("N-ACTION: %v", err)
	}

	if _, err := assoc.NDelete(dialCtx, ae.DeleteRequest{
		RequestedSOPClassUID:    filmSession,
		MetaSOPClassUID:         printManagementSOPClass,
		RequestedSOPInstanceUID: "1.2.3.4.5",
	}); err != nil {
		t.Fatalf("N-DELETE: %v", err)
	}

	mu.Lock()
	want := []string{filmSession, imageBox, filmBox, filmSession}
	if len(got) != len(want) {
		mu.Unlock()
		t.Fatalf("commands saw %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			mu.Unlock()
			t.Fatalf("commands saw %v want %v", got, want)
		}
	}
	mu.Unlock()

	cancel()
	<-errCh
}
