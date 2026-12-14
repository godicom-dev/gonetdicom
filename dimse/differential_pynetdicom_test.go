package dimse_test

// Differential command sets against pynetdicom: the same C-service commands
// are encoded by both implementations and compared byte for byte. The wire
// format of a command set is the one place where the two must not differ at
// all — a peer decodes what is there, not what was meant — so this check is
// exact rather than a dump comparison.

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/godicom-dev/gonetdicom/dimse"
)

const dimseDiffScript = `
import json, sys
sys.path.insert(0, sys.argv[1])
from io import BytesIO
from pynetdicom.dimse_primitives import (
    C_ECHO, C_STORE, C_FIND, C_GET, C_MOVE, C_CANCEL,
    N_EVENT_REPORT, N_GET, N_SET, N_ACTION, N_CREATE, N_DELETE,
)
from pynetdicom.dimse_messages import (
    C_ECHO_RQ, C_ECHO_RSP, C_STORE_RQ, C_STORE_RSP,
    C_FIND_RQ, C_FIND_RSP, C_GET_RQ, C_GET_RSP,
    C_MOVE_RQ, C_MOVE_RSP, C_CANCEL_RQ,
    N_EVENT_REPORT_RQ, N_EVENT_REPORT_RSP, N_GET_RQ, N_GET_RSP,
    N_SET_RQ, N_SET_RSP, N_ACTION_RQ, N_ACTION_RSP,
    N_CREATE_RQ, N_CREATE_RSP, N_DELETE_RQ, N_DELETE_RSP,
)
from pydicom.tag import Tag

def cmd(prim, cls):
    msg = cls()
    msg.primitive_to_message(prim)
    pdvs = list(msg.encode_msg(1, 16382))
    # The value is the encoded PDV: the 1-byte message control header then the
    # command set (PS3.8 9.3.5); the context id is the tuple's other element.
    return pdvs[0].presentation_data_value_list[0][1][1:].hex()

VERIFICATION = "1.2.840.10008.1.1"
CT = "1.2.840.10008.5.1.4.1.1.2"
SOP = "1.2.3.4.5.6.7.8"
STUDY_FIND = "1.2.840.10008.5.1.4.1.2.2.1"
PATIENT_GET = "1.2.840.10008.5.1.4.1.2.1.3"
STUDY_MOVE = "1.2.840.10008.5.1.4.1.2.2.2"

cases = {}

p = C_ECHO(); p.MessageID = 1; p.AffectedSOPClassUID = VERIFICATION
cases["C-ECHO-RQ"] = cmd(p, C_ECHO_RQ)

p = C_ECHO(); p.MessageIDBeingRespondedTo = 1; p.AffectedSOPClassUID = VERIFICATION; p.Status = 0x0000
cases["C-ECHO-RSP"] = cmd(p, C_ECHO_RSP)

p = C_STORE(); p.MessageID = 3; p.Priority = 2
p.AffectedSOPClassUID = CT; p.AffectedSOPInstanceUID = SOP
p.DataSet = BytesIO(b"placeholder")
cases["C-STORE-RQ"] = cmd(p, C_STORE_RQ)

p = C_STORE(); p.MessageID = 3; p.Priority = 2
p.AffectedSOPClassUID = CT; p.AffectedSOPInstanceUID = SOP
p.MoveOriginatorApplicationEntityTitle = "MOVESCU"
p.MoveOriginatorMessageID = 7
p.DataSet = BytesIO(b"placeholder")
cases["C-STORE-RQ-move"] = cmd(p, C_STORE_RQ)

p = C_STORE(); p.MessageIDBeingRespondedTo = 3
p.AffectedSOPClassUID = CT; p.AffectedSOPInstanceUID = SOP; p.Status = 0x0000
cases["C-STORE-RSP"] = cmd(p, C_STORE_RSP)

p = C_FIND(); p.MessageID = 5; p.Priority = 0; p.AffectedSOPClassUID = STUDY_FIND
p.Identifier = BytesIO(b"placeholder")
cases["C-FIND-RQ"] = cmd(p, C_FIND_RQ)

p = C_FIND(); p.MessageIDBeingRespondedTo = 5; p.AffectedSOPClassUID = STUDY_FIND
p.Status = 0xFF00; p.Identifier = BytesIO(b"placeholder")
cases["C-FIND-RSP"] = cmd(p, C_FIND_RSP)

p = C_GET(); p.MessageID = 9; p.Priority = 0; p.AffectedSOPClassUID = PATIENT_GET
p.Identifier = BytesIO(b"placeholder")
cases["C-GET-RQ"] = cmd(p, C_GET_RQ)

p = C_GET(); p.MessageIDBeingRespondedTo = 9; p.AffectedSOPClassUID = PATIENT_GET
p.Status = 0x0000
p.NumberOfRemainingSuboperations = 0
p.NumberOfCompletedSuboperations = 1
p.NumberOfFailedSuboperations = 0
p.NumberOfWarningSuboperations = 0
cases["C-GET-RSP"] = cmd(p, C_GET_RSP)

p = C_MOVE(); p.MessageID = 11; p.Priority = 0
p.AffectedSOPClassUID = STUDY_MOVE; p.MoveDestination = "STORESCP"
p.Identifier = BytesIO(b"placeholder")
cases["C-MOVE-RQ"] = cmd(p, C_MOVE_RQ)

p = C_MOVE(); p.MessageIDBeingRespondedTo = 11; p.AffectedSOPClassUID = STUDY_MOVE
p.Status = 0x0000
p.NumberOfRemainingSuboperations = 0
p.NumberOfCompletedSuboperations = 1
p.NumberOfFailedSuboperations = 0
p.NumberOfWarningSuboperations = 0
cases["C-MOVE-RSP"] = cmd(p, C_MOVE_RSP)

p = C_CANCEL(); p.MessageIDBeingRespondedTo = 5
cases["C-CANCEL-RQ"] = cmd(p, C_CANCEL_RQ)

FILM = "1.2.840.10008.5.1.1.1"
STORAGE_COMMIT = "1.2.840.10008.1.20.1"

p = N_EVENT_REPORT(); p.MessageID = 13; p.EventTypeID = 1
p.AffectedSOPClassUID = STORAGE_COMMIT; p.AffectedSOPInstanceUID = SOP
p.EventInformation = BytesIO(b"placeholder")
cases["N-EVENT-REPORT-RQ"] = cmd(p, N_EVENT_REPORT_RQ)

p = N_EVENT_REPORT(); p.MessageIDBeingRespondedTo = 13; p.EventTypeID = 1
p.AffectedSOPClassUID = STORAGE_COMMIT; p.AffectedSOPInstanceUID = SOP; p.Status = 0
p.EventReply = BytesIO(b"placeholder")
cases["N-EVENT-REPORT-RSP"] = cmd(p, N_EVENT_REPORT_RSP)

p = N_GET(); p.MessageID = 15; p.RequestedSOPClassUID = FILM
p.RequestedSOPInstanceUID = SOP
p.AttributeIdentifierList = [Tag(0x00080060), Tag(0x00100010)]
cases["N-GET-RQ"] = cmd(p, N_GET_RQ)

p = N_GET(); p.MessageIDBeingRespondedTo = 15
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP; p.Status = 0
p.AttributeList = BytesIO(b"placeholder")
cases["N-GET-RSP"] = cmd(p, N_GET_RSP)

p = N_SET(); p.MessageID = 17; p.RequestedSOPClassUID = FILM
p.RequestedSOPInstanceUID = SOP
p.ModificationList = BytesIO(b"placeholder")
cases["N-SET-RQ"] = cmd(p, N_SET_RQ)

p = N_SET(); p.MessageIDBeingRespondedTo = 17
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP; p.Status = 0
p.AttributeList = BytesIO(b"placeholder")
cases["N-SET-RSP"] = cmd(p, N_SET_RSP)

p = N_ACTION(); p.MessageID = 19; p.ActionTypeID = 1
p.RequestedSOPClassUID = FILM; p.RequestedSOPInstanceUID = SOP
p.ActionInformation = BytesIO(b"placeholder")
cases["N-ACTION-RQ"] = cmd(p, N_ACTION_RQ)

p = N_ACTION(); p.MessageIDBeingRespondedTo = 19; p.ActionTypeID = 1
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP; p.Status = 0
p.ActionReply = BytesIO(b"placeholder")
cases["N-ACTION-RSP"] = cmd(p, N_ACTION_RSP)

p = N_CREATE(); p.MessageID = 21
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP
p.AttributeList = BytesIO(b"placeholder")
cases["N-CREATE-RQ"] = cmd(p, N_CREATE_RQ)

p = N_CREATE(); p.MessageIDBeingRespondedTo = 21
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP; p.Status = 0
p.AttributeList = BytesIO(b"placeholder")
cases["N-CREATE-RSP"] = cmd(p, N_CREATE_RSP)

p = N_DELETE(); p.MessageID = 23
p.RequestedSOPClassUID = FILM; p.RequestedSOPInstanceUID = SOP
cases["N-DELETE-RQ"] = cmd(p, N_DELETE_RQ)

p = N_DELETE(); p.MessageIDBeingRespondedTo = 23
p.AffectedSOPClassUID = FILM; p.AffectedSOPInstanceUID = SOP; p.Status = 0
cases["N-DELETE-RSP"] = cmd(p, N_DELETE_RSP)

print("DIMSE_JSON", json.dumps(cases), flush=True)
`

func TestDifferentialPynetdicomCommandSets(t *testing.T) {
	t.Parallel()

	py := pynetdicomPython(t)
	out, err := exec.Command(py, "-u", "-I", "-c", dimseDiffScript, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
	var reference map[string]string
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "DIMSE_JSON ")
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(rest), &reference); err != nil {
			t.Fatalf("decode pynetdicom output: %v", err)
		}
	}
	if reference == nil {
		t.Fatalf("no JSON in pynetdicom output:\n%s", out)
	}

	const (
		verification  = "1.2.840.10008.1.1"
		ct            = "1.2.840.10008.5.1.4.1.1.2"
		sop           = "1.2.3.4.5.6.7.8"
		studyFind     = "1.2.840.10008.5.1.4.1.2.2.1"
		patientGet    = "1.2.840.10008.5.1.4.1.2.1.3"
		studyMove     = "1.2.840.10008.5.1.4.1.2.2.2"
		film          = "1.2.840.10008.5.1.1.1"
		storageCommit = "1.2.840.10008.1.20.1"
	)
	subOps := dimse.SubOperations{Completed: 1, Present: true}

	ours := map[string]interface{ Encode() ([]byte, error) }{
		"C-ECHO-RQ": &dimse.CEchoRQ{MessageID: 1, AffectedSOPClassUID: verification},
		"C-ECHO-RSP": &dimse.CEchoRSP{
			MessageIDBeingRespondedTo: 1, AffectedSOPClassUID: verification, Status: 0x0000,
		},
		"C-STORE-RQ": &dimse.CStoreRQ{
			MessageID: 3, Priority: 2,
			AffectedSOPClassUID: ct, AffectedSOPInstanceUID: sop,
		},
		"C-STORE-RQ-move": &dimse.CStoreRQ{
			MessageID: 3, Priority: 2,
			AffectedSOPClassUID: ct, AffectedSOPInstanceUID: sop,
			MoveOriginatorApplicationEntityTitle: "MOVESCU",
			MoveOriginatorMessageID:              7,
			HasMoveOriginator:                    true,
		},
		"C-STORE-RSP": &dimse.CStoreRSP{
			MessageIDBeingRespondedTo: 3,
			AffectedSOPClassUID:       ct, AffectedSOPInstanceUID: sop, Status: 0x0000,
		},
		"C-FIND-RQ": &dimse.CFindRQ{MessageID: 5, Priority: 0, AffectedSOPClassUID: studyFind},
		"C-FIND-RSP": &dimse.CFindRSP{
			MessageIDBeingRespondedTo: 5, AffectedSOPClassUID: studyFind,
			Status: 0xFF00, HasDataset: true,
		},
		"C-GET-RQ": &dimse.CGetRQ{MessageID: 9, Priority: 0, AffectedSOPClassUID: patientGet},
		"C-GET-RSP": &dimse.CGetRSP{
			MessageIDBeingRespondedTo: 9, AffectedSOPClassUID: patientGet,
			Status: 0x0000, SubOperations: subOps, HasDataset: false,
		},
		"C-MOVE-RQ": &dimse.CMoveRQ{
			MessageID: 11, Priority: 0,
			AffectedSOPClassUID: studyMove, MoveDestination: "STORESCP",
		},
		"C-MOVE-RSP": &dimse.CMoveRSP{
			MessageIDBeingRespondedTo: 11, AffectedSOPClassUID: studyMove,
			Status: 0x0000, SubOperations: subOps,
		},
		"C-CANCEL-RQ": &dimse.CCancelRQ{MessageIDBeingRespondedTo: 5},
		"N-EVENT-REPORT-RQ": &dimse.NEventReportRQ{
			MessageID: 13, EventTypeID: 1,
			AffectedSOPClassUID: storageCommit, AffectedSOPInstanceUID: sop,
			HasDataset: true,
		},
		"N-EVENT-REPORT-RSP": &dimse.NEventReportRSP{
			MessageIDBeingRespondedTo: 13, EventTypeID: 1,
			AffectedSOPClassUID: storageCommit, AffectedSOPInstanceUID: sop,
			Status: 0, HasDataset: true,
		},
		"N-GET-RQ": &dimse.NGetRQ{
			MessageID: 15, RequestedSOPClassUID: film, RequestedSOPInstanceUID: sop,
			AttributeIdentifierList: []dimse.Tag{0x00080060, 0x00100010},
		},
		"N-GET-RSP": &dimse.NGetRSP{
			MessageIDBeingRespondedTo: 15,
			AffectedSOPClassUID:       film, AffectedSOPInstanceUID: sop,
			Status: 0, HasDataset: true,
		},
		"N-SET-RQ": &dimse.NSetRQ{
			MessageID: 17, RequestedSOPClassUID: film, RequestedSOPInstanceUID: sop,
			HasDataset: true,
		},
		"N-SET-RSP": &dimse.NSetRSP{
			MessageIDBeingRespondedTo: 17,
			AffectedSOPClassUID:       film, AffectedSOPInstanceUID: sop,
			Status: 0, HasDataset: true,
		},
		"N-ACTION-RQ": &dimse.NActionRQ{
			MessageID: 19, ActionTypeID: 1,
			RequestedSOPClassUID: film, RequestedSOPInstanceUID: sop,
			HasDataset: true,
		},
		"N-ACTION-RSP": &dimse.NActionRSP{
			MessageIDBeingRespondedTo: 19, ActionTypeID: 1,
			AffectedSOPClassUID: film, AffectedSOPInstanceUID: sop,
			Status: 0, HasDataset: true,
		},
		"N-CREATE-RQ": &dimse.NCreateRQ{
			MessageID: 21, AffectedSOPClassUID: film, AffectedSOPInstanceUID: sop,
			HasDataset: true,
		},
		"N-CREATE-RSP": &dimse.NCreateRSP{
			MessageIDBeingRespondedTo: 21,
			AffectedSOPClassUID:       film, AffectedSOPInstanceUID: sop,
			Status: 0, HasDataset: true,
		},
		"N-DELETE-RQ": &dimse.NDeleteRQ{
			MessageID: 23, RequestedSOPClassUID: film, RequestedSOPInstanceUID: sop,
		},
		"N-DELETE-RSP": &dimse.NDeleteRSP{
			MessageIDBeingRespondedTo: 23,
			AffectedSOPClassUID:       film, AffectedSOPInstanceUID: sop,
			Status: 0,
		},
	}

	for name, cmd := range ours {
		want, ok := reference[name]
		if !ok {
			t.Errorf("%s: pynetdicom produced no encoding", name)
			continue
		}
		got, err := cmd.Encode()
		if err != nil {
			t.Errorf("%s: encode: %v", name, err)
			continue
		}
		if gotHex := hexEncode(got); gotHex != want {
			t.Errorf("%s: command sets differ\n  pynetdicom %s\n  godicom    %s", name, want, gotHex)
		}
	}
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0x0f])
	}
	return string(out)
}

// pynetdicomPython returns a Python that can import pynetdicom, or skips.
func pynetdicomPython(t *testing.T) string {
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
		cmd := exec.Command(c, "-I", "-c", "import pynetdicom")
		if err := cmd.Run(); err == nil {
			return c
		}
	}
	t.Skip("differential: no python with pynetdicom (set PYNETDICOM_PYTHON, or create .interop-venv)")
	return ""
}
