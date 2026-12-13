package ae_test

// Interop tests: a real pynetdicom talks to this package, and this package
// talks to a real pynetdicom. These exist because "the code looks like
// pynetdicom's" is not evidence of interoperability — the print management
// meta SOP Class (pynetdicom's send_n_create(..., meta_uid=...)) was a gap that
// only showed up when a printer was driven through it.
//
// They skip unless a Python with pynetdicom is available. To run them:
//
//	python -m venv .interop-venv
//	.interop-venv/Scripts/python.exe -m pip install pynetdicom   (Windows)
//	./.interop-venv/bin/python -m pip install pynetdicom         (elsewhere)
//	go test -run TestInterop ./ae -v
//
// PYNETDICOM_PYTHON overrides the interpreter.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// interopPython returns a Python interpreter that can import pynetdicom, or
// skips the test.
func interopPython(t *testing.T) string {
	t.Helper()
	var candidates []string
	if p := os.Getenv("PYNETDICOM_PYTHON"); p != "" {
		candidates = append(candidates, p)
	}
	venv := filepath.Join("..", ".interop-venv")
	if runtime.GOOS == "windows" {
		candidates = append(candidates, filepath.Join(venv, "Scripts", "python.exe"))
	} else {
		candidates = append(candidates, filepath.Join(venv, "bin", "python"))
	}
	candidates = append(candidates, "python3", "python")
	for _, c := range candidates {
		if err := exec.Command(c, "-c", "import pynetdicom").Run(); err == nil {
			return c
		}
	}
	t.Skip("interop: no python with pynetdicom (set PYNETDICOM_PYTHON, or create ../.interop-venv)")
	return ""
}

// listenLoopback binds a loopback listener and returns it with its port. The
// caller passes the listener to serveOn, which owns the shutdown.
func listenLoopback(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port
}

// TestInteropPythonSCUToGoSCP runs pynetdicom's SCU against this package's SCP:
// C-ECHO, C-STORE, then N-CREATE naming the meta SOP Class for the presentation
// context while the command names Basic Film Session.
func TestInteropPythonSCUToGoSCP(t *testing.T) {
	py := interopPython(t)
	ln, port := listenLoopback(t)

	meta := string(uid.BasicGrayscalePrintManagementMeta)
	session := string(uid.BasicFilmSession)
	serveOn(t, ln, ae.ServerConfig{
		AETitle: "GOSCP",
		Logger:  slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})),
		AcceptedAbstractSyntaxes: []string{
			pdu.VerificationSOPClass,
			string(uid.CTImageStorage),
			meta,
			session,
		},
		OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
			_, _ = io.Copy(io.Discard, ev.Stream())
			return dimse.StatusSuccess
		},
		OnNCreate: func(_ context.Context, req ae.CreateRequest) ae.CreateResult {
			return ae.CreateResult{
				Status:                 dimse.StatusSuccess,
				AffectedSOPClassUID:    req.AffectedSOPClassUID,
				AffectedSOPInstanceUID: "1.2.3.4.5",
			}
		},
	})

	script := `
import sys
from pynetdicom import AE
from pydicom import dcmread
from pydicom.dataset import Dataset

port = int(sys.argv[1])
ds = dcmread("../pynetdicom/pynetdicom/tests/dicom_files/CTImageStorage.dcm")

# A non-empty Attribute List: pynetdicom's encode_msg() announces a dataset in
# the command but sends no PDV when the list encodes to zero bytes, which a
# strict receiver waits out. A real print client sets MediumType, so the test
# takes the path a real client takes.
film_session = Dataset()
film_session.MediumType = "BLUE FILM"

ae = AE(ae_title="PYSCU")
ae.add_requested_context("1.2.840.10008.1.1")
ae.add_requested_context("1.2.840.10008.5.1.4.1.1.2")
ae.add_requested_context("1.2.840.10008.5.1.1.9")

assoc = ae.associate("127.0.0.1", port, ae_title="GOSCP")
assert assoc.is_established, "association not established"
print("ECHO", assoc.send_c_echo().Status, flush=True)
print("STORE", assoc.send_c_store(ds).Status, flush=True)
rsp = assoc.send_n_create(
    film_session,
    "1.2.840.10008.5.1.1.1",
    "1.2.3.4.5",
    meta_uid="1.2.840.10008.5.1.1.9",
)
if rsp and hasattr(rsp[0], "Status"):
    print("NCREATE", rsp[0].Status, flush=True)
else:
    print("NCREATE timeout", flush=True)
assoc.release()
`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-c", script, strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		t.Fatalf("python SCU: %v\n%s", err, out)
	}
	for _, want := range []string{"ECHO 0", "STORE 0", "NCREATE 0"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in pynetdicom output:\n%s", want, out)
		}
	}
}

// TestInteropGoSCUToPythonSCP runs this package's SCU against a pynetdicom SCP
// that accepts the print management meta SOP Class, and asserts the command a
// real SCP receives names Basic Film Session rather than the meta class.
func TestInteropGoSCUToPythonSCP(t *testing.T) {
	py := interopPython(t)

	script := `
from pynetdicom import AE, evt
from pynetdicom.sop_class import BasicGrayscalePrintManagementMeta, CTImageStorage
from pydicom.dataset import Dataset

def on_n_create(event):
    print("AFFECTED", event.request.AffectedSOPClassUID, flush=True)
    # Part 7 10.1.5.1.4: a Success N-CREATE-RSP must name the created instance.
    ds = Dataset()
    ds.AffectedSOPInstanceUID = "1.2.3.4.5"
    return 0x0000, ds

def on_c_store(event):
    # Reaching this handler at all means pynetdicom parsed the command set and
    # the dataset our client sent, in that order.
    print("STORE", event.dataset.PatientID, flush=True)
    return 0x0000

ae = AE(ae_title="PYSCP")
ae.add_supported_context(BasicGrayscalePrintManagementMeta)
ae.add_supported_context(CTImageStorage)
server = ae.start_server(("127.0.0.1", 0), block=False,
                         evt_handlers=[(evt.EVT_N_CREATE, on_n_create),
                                       (evt.EVT_C_STORE, on_c_store)])
print("READY", server.server_address[1], flush=True)
server.serve_forever()
`
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-u", "-c", script)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	nextLine := func() (string, bool) {
		select {
		case l, ok := <-lines:
			return l, ok
		case <-ctx.Done():
			return "", false
		}
	}

	line, ok := nextLine()
	if !ok || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("python SCP did not report ready: %q", line)
	}
	port, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "READY ")))
	if err != nil {
		t.Fatalf("python SCP port %q: %v", line, err)
	}

	meta := string(uid.BasicGrayscalePrintManagementMeta)
	session := string(uid.BasicFilmSession)
	ct := string(uid.CTImageStorage)

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dialCancel()
	assoc, err := ae.Dial(dialCtx, ae.Config{
		AETitle: "GOSCU",
		PresentationContexts: []ae.PresentationContext{
			{
				ID:               1,
				AbstractSyntax:   meta,
				TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
			},
			{
				ID:               3,
				AbstractSyntax:   ct,
				TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
			},
		},
	}, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "PYSCP")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer releaseCancel()
		_ = assoc.Release(releaseCtx)
	}()

	res, err := assoc.NCreate(dialCtx, ae.CreateRequest{
		AffectedSOPClassUID: session,
		MetaSOPClassUID:     meta,
		AttributeListData:   nil,
	})
	if err != nil {
		t.Fatalf("N-CREATE: %v", err)
	}
	if res.Status != dimse.StatusSuccess {
		t.Fatalf("N-CREATE status 0x%04X", res.Status)
	}

	line, ok = nextLine()
	if !ok {
		t.Fatalf("pynetdicom SCP printed no AFFECTED line")
	}
	want := "AFFECTED " + session
	if strings.TrimSpace(line) != want {
		t.Errorf("real SCP saw %q, want %q", line, want)
	}
	if testing.Verbose() {
		fmt.Println("interop: pynetdicom SCP saw", line)
	}

	// A C-STORE exercises the other half of the encoder: a command set
	// followed by a dataset, which the N-CREATE above (no attribute list)
	// does not.
	ds := godicom.NewDataset()
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPClassUID"), godicom.VRUI, ct))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPInstanceUID"), godicom.VRUI, "1.2.3.4.6"))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "INTEROP"))
	storeRes, err := assoc.CStore(dialCtx, ae.StoreRequest{
		AffectedSOPClassUID:    ct,
		AffectedSOPInstanceUID: "1.2.3.4.6",
		Data:                   ds,
	})
	if err != nil {
		t.Fatalf("C-STORE: %v", err)
	}
	if storeRes.Status != dimse.StatusSuccess {
		t.Fatalf("C-STORE status 0x%04X", storeRes.Status)
	}

	line, ok = nextLine()
	if !ok {
		t.Fatalf("pynetdicom SCP printed no STORE line")
	}
	if want := "STORE INTEROP"; strings.TrimSpace(line) != want {
		t.Errorf("real SCP decoded %q, want %q", line, want)
	}
	if testing.Verbose() {
		fmt.Println("interop: pynetdicom SCP decoded", line)
	}
}
