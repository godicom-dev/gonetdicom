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
from pynetdicom.dimse_primitives import C_ECHO, C_STORE, C_FIND, C_GET, C_MOVE, C_CANCEL
from pynetdicom.dimse_messages import (
    C_ECHO_RQ, C_ECHO_RSP, C_STORE_RQ, C_STORE_RSP,
    C_FIND_RQ, C_FIND_RSP, C_GET_RQ, C_GET_RSP,
    C_MOVE_RQ, C_MOVE_RSP, C_CANCEL_RQ,
)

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
		verification = "1.2.840.10008.1.1"
		ct           = "1.2.840.10008.5.1.4.1.1.2"
		sop          = "1.2.3.4.5.6.7.8"
		studyFind    = "1.2.840.10008.5.1.4.1.2.2.1"
		patientGet   = "1.2.840.10008.5.1.4.1.2.1.3"
		studyMove    = "1.2.840.10008.5.1.4.1.2.2.2"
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
