package ae_test

// Differential association negotiation against pynetdicom: one A-ASSOCIATE-RQ
// carrying every optional user-information item is sent to our SCP and to a
// real pynetdicom acceptor, and both A-ASSOCIATE-ACs are decoded by our own
// pdu reader before comparison. The same request through the same decoder is
// what makes this a test of the acceptors rather than of two parsers.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/pdu"
)

const (
	ctSOPClass   = "1.2.840.10008.5.1.4.1.1.2"
	filmSOPClass = "1.2.840.10008.5.1.1.1"
	svcClassUID  = "1.2.840.10008.4.2"
	relatedUID   = "1.2.840.10008.5.1.4.1.1.2.1"
)

// negotiationRequest is the one RQ both acceptors are asked to answer.
func negotiationRequest() *pdu.AAssociateRQ {
	return &pdu.AAssociateRQ{
		CalledAETitle:          "NEG_SCP",
		CallingAETitle:         "NEG_SCU",
		ApplicationContextName: pdu.ApplicationContextName,
		PresentationContexts: []pdu.PresentationContextRQ{
			{ID: 1, AbstractSyntax: pdu.VerificationSOPClass,
				TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian}},
			{ID: 3, AbstractSyntax: ctSOPClass,
				TransferSyntaxes: []string{"1.2.840.10008.1.2.1"}},
		},
		UserInformation: pdu.UserInformation{
			MaxLength:                 pdu.DefaultMaxPDULength,
			ImplementationClassUID:    "1.2.826.0.1.3680043.10.541.3",
			ImplementationVersionName: "NEG_TEST",
			AsyncOperationsWindow:     &pdu.AsyncOperationsWindow{MaxInvoked: 2, MaxPerformed: 2},
			ExtendedNegotiations: []pdu.ExtendedNegotiation{
				{SOPClassUID: filmSOPClass, Info: []byte{0x01}},
			},
			CommonExtendedNegotiations: []pdu.CommonExtendedNegotiation{
				{SOPClassUID: ctSOPClass, ServiceClassUID: svcClassUID,
					RelatedGeneralSOPClasses: []string{relatedUID}},
			},
			RoleSelections: []pdu.RoleSelection{
				{SOPClassUID: filmSOPClass, SCURole: true, SCPRole: false},
			},
			UserIdentityRQ: &pdu.UserIdentityRQ{
				Type:                      pdu.UserIdentityUsername,
				PositiveResponseRequested: true,
				PrimaryField:              []byte("neguser"),
			},
		},
	}
}

// negotiated is one acceptor's answer, as our decoder reads it.
type negotiated struct {
	Roles          map[string][2]bool              `json:"roles"`
	AsyncOps       *pdu.AsyncOperationsWindow      `json:"async_ops"`
	Extended       []pdu.ExtendedNegotiation       `json:"extended"`
	CommonExtended []pdu.CommonExtendedNegotiation `json:"common_extended"`
	HasIdentityAC  bool                            `json:"has_identity_ac"`
	Rejected       string                          `json:"rejected,omitempty"`
	Error          string                          `json:"error,omitempty"`
}

func negotiate(addr string) negotiated {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return negotiated{Error: err.Error()}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := pdu.Write(conn, negotiationRequest()); err != nil {
		return negotiated{Error: "write: " + err.Error()}
	}
	reply, err := pdu.Read(conn)
	if err != nil {
		return negotiated{Error: "read: " + err.Error()}
	}
	switch r := reply.(type) {
	case *pdu.AAssociateAC:
		out := negotiated{
			Roles:          make(map[string][2]bool),
			AsyncOps:       r.UserInformation.AsyncOperationsWindow,
			Extended:       r.UserInformation.ExtendedNegotiations,
			CommonExtended: r.UserInformation.CommonExtendedNegotiations,
			HasIdentityAC:  r.UserInformation.UserIdentityAC != nil,
		}
		for _, role := range r.UserInformation.RoleSelections {
			out.Roles[role.SOPClassUID] = [2]bool{role.SCURole, role.SCPRole}
		}
		return out
	case *pdu.AAssociateRJ:
		return negotiated{Rejected: fmt.Sprintf("%d/%d/%d", r.Result, r.Source, r.ReasonDiagnostic)}
	default:
		return negotiated{Error: fmt.Sprintf("unexpected %T", reply)}
	}
}

func TestDifferentialPynetdicomNegotiation(t *testing.T) {
	t.Parallel()

	py := pynetdicomPythonForAE(t)

	var sawIdentity bool
	cfg := ae.ServerConfig{
		AETitle:                   "NEG_SCP",
		MaxPDULength:              16382,
		ImplementationClassUID:    "1.2.826.0.1.3680043.10.541.3",
		ImplementationVersionName: "GODICOM",
		AcceptedAbstractSyntaxes:  []string{pdu.VerificationSOPClass, ctSOPClass},
		RoleSelections: []pdu.RoleSelection{
			{SOPClassUID: filmSOPClass, SCURole: true, SCPRole: false},
		},
		AsyncOperationsWindow: &pdu.AsyncOperationsWindow{MaxInvoked: 3, MaxPerformed: 4},
		ExtendedNegotiation: func(string, []byte) ([]byte, bool) {
			return []byte{0xAA}, true
		},
		CommonExtendedNegotiation: func(pdu.CommonExtendedNegotiation) bool { return true },
		OnUserIdentity: func(_ context.Context, _ pdu.UserIdentityRQ) (bool, []byte) {
			sawIdentity = true
			return true, []byte("GO-ACCEPT")
		},
	}
	addr := serveSCP(t, cfg)

	ours := negotiate(addr)
	if !sawIdentity {
		t.Errorf("our SCP never saw the User Identity RQ")
	}

	next, stop := startPythonPeer(t, py, negotiationServerScript)
	defer stop()
	port, ok := readyPort(t, next)
	if !ok {
		t.Fatalf("pynetdicom acceptor did not start")
	}
	theirs := negotiate("127.0.0.1:" + strconv.Itoa(port))

	if ours.Error != "" || theirs.Error != "" {
		t.Fatalf("errors: ours %q, pynetdicom %q", ours.Error, theirs.Error)
	}
	if ours.Rejected != "" || theirs.Rejected != "" {
		t.Fatalf("rejected: ours %q, pynetdicom %q", ours.Rejected, theirs.Rejected)
	}
	t.Logf("pynetdicom answered %s", mustJSON(theirs))
	t.Logf("godicom answered   %s", mustJSON(ours))

	// The two acceptors are configured to answer the same way. Any difference
	// is either a policy difference recorded below or a bug in one of them.
	assertSame(t, "SOP Class Extended", mustJSON(ours.Extended), mustJSON(theirs.Extended))
	// SOP Class Common Extended Negotiation travels one way (PS3.8 D.3.3.6):
	// neither acceptor may answer it, so both ACs must carry none.
	assertSame(t, "Common Extended", mustJSON(ours.CommonExtended), mustJSON(theirs.CommonExtended))

	// Two documented differences, each already pinned by the source quoted:
	//
	//   - Async Operations: pynetdicom answers 1/1 unconditionally
	//     (acse.py: _check_async_ops sets 1/1 and its comment says the
	//     requestor's values are ignored because async ops is not supported).
	//     We answer what ServerConfig.AsyncOperationsWindow says.
	//   - User Identity: pynetdicom returns a server response only for
	//     identity types 3-5 (acse.py: _check_user_identity gates on
	//     req.user_identity_type in [3, 4, 5]); a type 1 username gets an
	//     accepted association and no response. We return a response when the
	//     handler produced one and the requestor asked for it.
	if theirs.AsyncOps != nil {
		if g := ours.AsyncOps; g == nil || g.MaxInvoked != 3 || g.MaxPerformed != 4 {
			t.Errorf("Async Operations: we answered %v, want the configured 3/4", g)
		}
		if g := theirs.AsyncOps; g.MaxInvoked != 1 || g.MaxPerformed != 1 {
			t.Errorf("Async Operations: pynetdicom answered %v; its 1/1 policy may have changed", g)
		}
	}
	// Both acceptors answer only identity types 3-5 with a server response
	// (pynetdicom gates on req.user_identity_type in [3, 4, 5]); a type 1
	// username gets an accepted association and no item, so both are false.
	assertSame(t, "User Identity AC present", fmt.Sprint(ours.HasIdentityAC), fmt.Sprint(theirs.HasIdentityAC))
}

func assertSame(t *testing.T, what, ours, theirs string) {
	t.Helper()
	if ours != theirs {
		t.Errorf("%s differs\n  pynetdicom %s\n  godicom    %s", what, theirs, ours)
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// negotiationServerScript starts a pynetdicom acceptor answering every
// negotiable item the way our SCP is configured to.
const negotiationServerScript = `
import sys, time
sys.path.insert(0, "../")
from pynetdicom import AE, evt
from pynetdicom.pdu_primitives import (
    SOPClassExtendedNegotiation, SOPClassCommonExtendedNegotiation,
)

VERIFICATION = "1.2.840.10008.1.1"
CT = "1.2.840.10008.5.1.4.1.1.2"
FILM = "1.2.840.10008.5.1.1.1"
SVC = "1.2.840.10008.4.2"
RELATED = "1.2.840.10008.5.1.4.1.1.2.1"

ae = AE(ae_title="NEG_SCP")
ae.add_supported_context(VERIFICATION)
ae.add_supported_context(CT)
ae.acse_timeout = 10
ae.dimse_timeout = 10

def handle_async(event):
    return (3, 4)

def handle_extended(event):
    # {SOP Class UID: application information}
    return {FILM: b"\xaa"}

def handle_common(event):
    return {}

def handle_userid(event):
    return True, b"PY-ACCEPT"

handlers = [
    (evt.EVT_ASYNC_OPS, handle_async),
    (evt.EVT_SOP_EXTENDED, handle_extended),
    (evt.EVT_SOP_COMMON, handle_common),
    (evt.EVT_USER_ID, handle_userid),
]
server = ae.start_server(("127.0.0.1", 0), block=False, evt_handlers=handlers)
print("READY %d" % server.socket.getsockname()[1], flush=True)
# The parent kills the process; stdin is /dev/null here, so sleep instead.
while True:
    time.sleep(1)
`

// pynetdicomPythonForAE returns a Python with pynetdicom, or skips the test.
func pynetdicomPythonForAE(t *testing.T) string {
	t.Helper()
	var candidates []string
	if p := os.Getenv("PYNETDICOM_PYTHON"); p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates,
		"../.interop-venv/Scripts/python.exe",
		"../.interop-venv/bin/python",
		"python3", "python",
	)
	for _, c := range candidates {
		if err := exec.Command(c, "-I", "-c", "import pynetdicom").Run(); err == nil {
			return c
		}
	}
	t.Skip("differential: no python with pynetdicom (set PYNETDICOM_PYTHON, or create .interop-venv)")
	return ""
}
