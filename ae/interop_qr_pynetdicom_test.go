package ae_test

// Query/Retrieve interop: a real pynetdicom and this package exchange C-FIND
// in both directions. The identifier, the Pending sequence and the final
// status are where two implementations disagree in practice, and none of them
// is visible from either side's source.

import (
	"bufio"
	"context"
	"iter"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
	"github.com/godicom-dev/gonetdicom/pdu"
)

// TestInteropPythonSCUToGoSCPCFind runs pynetdicom's C-FIND against our SCP
// and checks the answers and the identifier that reached the handler.
func TestInteropPythonSCUToGoSCPCFind(t *testing.T) {
	py := interopPython(t)
	ln, port := listenLoopback(t)

	const model = ae.StudyRootQueryRetrieveInformationModelFind
	seen := make(chan string, 1)

	serveOn(t, ln, ae.ServerConfig{
		AETitle:                  "GOSCP",
		AcceptedAbstractSyntaxes: []string{model},
		OnCFind: func(_ context.Context, req ae.FindRequest) iter.Seq2[ae.FindMatch, error] {
			if req.IdentifierData != nil {
				if v, ok := req.IdentifierData.GetString(godicom.MustTag("PatientID")); ok {
					seen <- v
				}
			}
			mk := func(u string) *godicom.Dataset {
				ds := godicom.NewDataset()
				ds.Set(godicom.NewDataElement(godicom.MustTag("StudyInstanceUID"), godicom.VRUI, u))
				return ds
			}
			return ae.FindSeq([]ae.FindMatch{
				{Status: dimse.StatusPending, Identifier: mk("1.2.3.4.1")},
				{Status: dimse.StatusPending, Identifier: mk("1.2.3.4.2")},
			})
		},
	})

	script := `
import sys
from pynetdicom import AE
from pydicom.dataset import Dataset

port = int(sys.argv[1])
ds = Dataset()
ds.QueryRetrieveLevel = "STUDY"
ds.PatientID = "ALICE"

ae = AE(ae_title="PYSCU")
ae.add_requested_context("1.2.840.10008.5.1.4.1.2.2.1")
assoc = ae.associate("127.0.0.1", port, ae_title="GOSCP")
assert assoc.is_established, "association not established"
pend, final, uids = 0, None, []
for status, ident in assoc.send_c_find(ds, "1.2.840.10008.5.1.4.1.2.2.1"):
    if ident is not None:
        uids.append(str(ident.StudyInstanceUID))
    if status.Status == 0xFF00:
        pend += 1
    else:
        final = status.Status
print("FIND", pend, final, ",".join(uids), flush=True)
assoc.release()
`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-I", "-c", script, strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		t.Fatalf("python SCU: %v\n%s", err, out)
	}
	if want := "FIND 2 0 1.2.3.4.1,1.2.3.4.2"; !strings.Contains(string(out), want) {
		t.Errorf("pynetdicom saw a different C-FIND result:\n%s\nwant %q", out, want)
	}

	select {
	case got := <-seen:
		if got != "ALICE" {
			t.Errorf("handler received PatientID %q, want ALICE", got)
		}
	case <-time.After(time.Second):
		t.Error("C-FIND handler never saw the identifier")
	}
}

// TestInteropGoSCUToPythonSCPCFind runs our C-FIND against a pynetdicom SCP
// and checks the Pending sequence, the identifiers and the final status.
func TestInteropGoSCUToPythonSCPCFind(t *testing.T) {
	py := interopPython(t)

	script := `
from pynetdicom import AE, evt
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelFind
from pydicom.dataset import Dataset

def on_c_find(event):
    print("QUERY", event.identifier.PatientID, flush=True)
    for uid in ("1.2.3.4.7", "1.2.3.4.8"):
        ds = Dataset()
        ds.StudyInstanceUID = uid
        yield 0xFF00, ds
    yield 0x0000, None

ae = AE(ae_title="PYSCP")
ae.add_supported_context(StudyRootQueryRetrieveInformationModelFind)
server = ae.start_server(("127.0.0.1", 0), block=False,
                         evt_handlers=[(evt.EVT_C_FIND, on_c_find)])
print("READY", server.server_address[1], flush=True)
server.serve_forever()
`
	next, stop := startPythonPeer(t, py, script)
	defer stop()

	port, ok := readyPort(t, next)
	if !ok {
		t.Fatal("python SCP did not report a ready port")
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dialCancel()
	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "GOSCU",
		PresentationContexts: []ae.PresentationContext{{
			AbstractSyntax:   ae.StudyRootQueryRetrieveInformationModelFind,
			TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
		}},
	}, "127.0.0.1:"+strconv.Itoa(port), "PYSCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer releaseCancel()
		_ = assoc.Release(releaseCtx)
	}()

	query := godicom.NewDataset()
	query.Set(godicom.NewDataElement(godicom.MustTag("QueryRetrieveLevel"), godicom.VRCS, "STUDY"))
	query.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "ALICE"))

	matches, err := assoc.CFind(dialCtx, ae.FindRequest{
		QueryModel:     ae.StudyRootQueryRetrieveInformationModelFind,
		IdentifierData: query,
	})
	if err != nil {
		t.Fatalf("C-FIND: %v", err)
	}
	if len(matches) != 3 {
		t.Fatalf("got %d responses, want 2 Pending and 1 final: %+v", len(matches), matches)
	}
	for i, want := range []string{"1.2.3.4.7", "1.2.3.4.8"} {
		if matches[i].Status != dimse.StatusPending {
			t.Errorf("response %d status 0x%04X, want Pending", i, matches[i].Status)
		}
		if matches[i].Identifier == nil {
			t.Fatalf("response %d has no identifier", i)
		}
		if got, _ := matches[i].Identifier.GetString(godicom.MustTag("StudyInstanceUID")); got != want {
			t.Errorf("response %d StudyInstanceUID %q, want %q", i, got, want)
		}
	}
	if matches[2].Status != dimse.StatusSuccess {
		t.Errorf("final status 0x%04X, want Success", matches[2].Status)
	}
	if matches[2].Identifier != nil {
		t.Error("the final response carried an identifier")
	}

	if line, ok := next(); !ok || strings.TrimSpace(line) != "QUERY ALICE" {
		t.Errorf("pynetdicom SCP saw %q, want %q", line, "QUERY ALICE")
	}
}

// TestInteropPythonSCUToGoSCPMove is the three-party path: pynetdicom asks
// our SCP for a C-MOVE, our SCP opens a second association to a real
// pynetdicom Storage SCP, and the instance has to arrive there.
func TestInteropPythonSCUToGoSCPMove(t *testing.T) {
	py := interopPython(t)

	// The destination: a pynetdicom Storage SCP.
	storeNext, storeStop := startPythonPeer(t, py, `
from pynetdicom import AE, evt
from pynetdicom.sop_class import CTImageStorage

def on_c_store(event):
    print("STORED", event.dataset.PatientID, flush=True)
    return 0x0000

ae = AE(ae_title="PYSTORE")
ae.add_supported_context(CTImageStorage)
server = ae.start_server(("127.0.0.1", 0), block=False,
                         evt_handlers=[(evt.EVT_C_STORE, on_c_store)])
print("READY", server.server_address[1], flush=True)
server.serve_forever()
`)
	defer storeStop()
	storePort, ok := readyPort(t, storeNext)
	if !ok {
		t.Fatal("destination SCP did not report a ready port")
	}

	const model = ae.StudyRootQueryRetrieveInformationModelMove
	ln, port := listenLoopback(t)

	ds := godicom.NewDataset()
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPClassUID"), godicom.VRUI, string(uid.CTImageStorage)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPInstanceUID"), godicom.VRUI, "1.2.3.4.9"))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "ALICE"))

	serveOn(t, ln, ae.ServerConfig{
		AETitle:                  "GOSCP",
		AcceptedAbstractSyntaxes: []string{model},
		OnCMove: func(_ context.Context, req ae.MoveRequest) iter.Seq2[*ae.RetrieveOp, error] {
			if req.MoveDestination != "PYSTORE" {
				t.Errorf("Move Destination %q, want PYSTORE", req.MoveDestination)
			}
			return ae.PlannedMoveOps(ae.MovePlan{
				Destination: &ae.MoveDestination{
					Addr:     net.JoinHostPort("127.0.0.1", strconv.Itoa(storePort)),
					CalledAE: "PYSTORE",
				},
				Stores: []ae.StoreRequest{{
					AffectedSOPClassUID:    string(uid.CTImageStorage),
					AffectedSOPInstanceUID: "1.2.3.4.9",
					Data:                   ds,
				}},
			})
		},
	})

	script := `
import sys
from pynetdicom import AE
from pydicom.dataset import Dataset

port = int(sys.argv[1])
ds = Dataset()
ds.QueryRetrieveLevel = "STUDY"
ds.PatientID = "ALICE"

ae = AE(ae_title="PYSCU")
ae.add_requested_context("1.2.840.10008.5.1.4.1.2.2.2")
assoc = ae.associate("127.0.0.1", port, ae_title="GOSCP")
assert assoc.is_established, "association not established"
pend, final, completed, first_remaining = 0, None, -1, -1
for status, ident in assoc.send_c_move(ds, "PYSTORE", "1.2.840.10008.5.1.4.1.2.2.2"):
    if status.Status == 0xFF00:
        if pend == 0:
            first_remaining = int(getattr(status, "NumberOfRemainingSuboperations", -1))
        pend += 1
    else:
        final = status.Status
        completed = int(getattr(status, "NumberOfCompletedSuboperations", -1))
print("MOVE", pend, final, completed, first_remaining, flush=True)
assoc.release()
`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-I", "-c", script, strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		t.Fatalf("python SCU: %v\n%s", err, out)
	}
	// Two Pending responses for one sub-operation, not one: this SCP opens the
	// batch with a Pending carrying Remaining = Total before the first store,
	// so a long first C-STORE does not leave the SCU with nothing to read.
	// pynetdicom's own SCP sends only the per-sub-operation Pending; the final
	// status and counts are the same on both.
	if want := "MOVE 2 0 1 1"; !strings.Contains(string(out), want) {
		t.Errorf("pynetdicom saw a different C-MOVE result:\n%s\nwant %q", out, want)
	}

	if line, ok := storeNext(); !ok || strings.TrimSpace(line) != "STORED ALICE" {
		t.Errorf("destination SCP saw %q, want %q", line, "STORED ALICE")
	}
}

// TestInteropPythonSCUToGoSCPGet checks the C-GET shape: the SCU negotiates
// the SCP role for the storage class, and our SCP stores over the association
// the C-GET arrived on. The pynetdicom SCU is the one that has to accept the
// C-STORE, so the role reply is what this test really checks.
func TestInteropPythonSCUToGoSCPGet(t *testing.T) {
	py := interopPython(t)
	ln, port := listenLoopback(t)

	const getModel = ae.PatientRootQueryRetrieveInformationModelGet
	ct := string(uid.CTImageStorage)

	ds := godicom.NewDataset()
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPClassUID"), godicom.VRUI, ct))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPInstanceUID"), godicom.VRUI, "1.2.3.4.10"))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "ALICE"))

	serveOn(t, ln, ae.ServerConfig{
		AETitle:                  "GOSCP",
		AcceptedAbstractSyntaxes: []string{getModel, ct},
		// Accept the requestor's proposed SCP role for the storage class: the
		// C-STORE sub-operations go out on the association the C-GET arrived
		// on, so this server is the SCU for them and the SCU is the SCP.
		RoleSelections: []pdu.RoleSelection{{
			SOPClassUID: ct,
			SCURole:     false,
			SCPRole:     true,
		}},
		OnCGet: func(_ context.Context, req ae.GetRequest) iter.Seq2[*ae.RetrieveOp, error] {
			return ae.PlannedOps(ae.GetPlan{
				Stores: []ae.StoreRequest{{
					AffectedSOPClassUID:    ct,
					AffectedSOPInstanceUID: "1.2.3.4.10",
					Data:                   ds,
				}},
			})
		},
	})

	script := `
import sys
from pynetdicom import AE, evt, build_role
from pynetdicom.sop_class import (
    PatientRootQueryRetrieveInformationModelGet,
    CTImageStorage,
)
from pydicom.dataset import Dataset

def on_c_store(event):
    print("STORED", event.dataset.PatientID, flush=True)
    return 0x0000

port = int(sys.argv[1])
ds = Dataset()
ds.QueryRetrieveLevel = "IMAGE"
ds.PatientID = "ALICE"

ae = AE(ae_title="PYSCU")
ae.add_requested_context(PatientRootQueryRetrieveInformationModelGet)
ae.add_requested_context(CTImageStorage)
role = build_role(CTImageStorage, scp_role=True)
assoc = ae.associate("127.0.0.1", port, ae_title="GOSCP", ext_neg=[role],
                     evt_handlers=[(evt.EVT_C_STORE, on_c_store)])
assert assoc.is_established, "association not established"
pend, final, completed = 0, None, -1
for status, ident in assoc.send_c_get(ds, PatientRootQueryRetrieveInformationModelGet):
    if status.Status == 0xFF00:
        pend += 1
    else:
        final = status.Status
        completed = int(getattr(status, "NumberOfCompletedSuboperations", -1))
print("GET", pend, final, completed, flush=True)
assoc.release()
`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-I", "-c", script, strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		t.Fatalf("python SCU: %v\n%s", err, out)
	}
	if want := "GET 1 0 1"; !strings.Contains(string(out), want) {
		t.Errorf("pynetdicom saw a different C-GET result:\n%s\nwant %q", out, want)
	}
	if want := "STORED ALICE"; !strings.Contains(string(out), want) {
		t.Errorf("the C-GET store never reached the SCU:\n%s\nwant %q", out, want)
	}
}

// startPythonPeer starts a Python process that serves until killed, returning
// a line reader over its stdout and a stop function.
func startPythonPeer(t *testing.T, py, script string) (next func() (string, bool), stop func()) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	cmd := exec.CommandContext(ctx, py, "-u", "-I", "-c", script)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	next = func() (string, bool) {
		select {
		case l, ok := <-lines:
			return l, ok
		case <-ctx.Done():
			return "", false
		}
	}
	stop = func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		cancel()
	}
	return next, stop
}

// readyPort reads the "READY <port>" line a Python peer prints before serving.
func readyPort(t *testing.T, next func() (string, bool)) (int, bool) {
	t.Helper()
	line, ok := next()
	if !ok {
		return 0, false
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "READY ")
	if !ok {
		return 0, false
	}
	port, err := strconv.Atoi(rest)
	if err != nil {
		t.Fatalf("READY line %q: %v", line, err)
	}
	return port, true
}
