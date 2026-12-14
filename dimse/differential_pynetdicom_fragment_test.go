package dimse_test

// Differential P-DATA fragmentation against pynetdicom: the same command set
// and dataset, under the same Maximum Length Received, must produce the same
// sequence of PDVs — same count, same sizes, same message control headers,
// byte for byte. Fragmentation is where a large dataset fails on a real
// network, and the failure is often "works against our own client".

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/godicom-dev/gonetdicom/dimse"
	"github.com/godicom-dev/gonetdicom/pdu"
)

const fragmentPythonScript = `
import json, sys, hashlib
sys.path.insert(0, "../")
from io import BytesIO
from pynetdicom.dimse_primitives import C_STORE
from pynetdicom.dimse_messages import C_STORE_RQ

CT = "1.2.840.10008.5.1.4.1.1.2"
SOP = "1.2.3.4.5.6.7.8"

def pdvs(max_pdu, ds_len):
    p = C_STORE()
    p.MessageID = 3
    p.Priority = 2
    p.AffectedSOPClassUID = CT
    p.AffectedSOPInstanceUID = SOP
    p.DataSet = BytesIO(b"\x00" * ds_len) if ds_len else BytesIO()
    msg = C_STORE_RQ()
    msg.primitive_to_message(p)
    out = []
    for frag in msg.encode_msg(1, max_pdu):
        for ctx, value in frag.presentation_data_value_list:
            out.append({
                "ctx": ctx,
                "mch": value[0],
                "len": len(value) - 1,
                "sha": hashlib.sha256(value[1:]).hexdigest(),
            })
    return out

cases = []
for max_pdu, ds_len in [(16382, 0), (16382, 100), (16382, 16376), (16382, 16377),
                        (16382, 32752), (4096, 10000), (512, 2000), (0, 50000)]:
    cases.append({"max_pdu": max_pdu, "ds_len": ds_len, "pdvs": pdvs(max_pdu, ds_len)})
print("FRAG_JSON", json.dumps(cases), flush=True)
`

type fragPDV struct {
	Ctx byte   `json:"ctx"`
	MCH byte   `json:"mch"`
	Len int    `json:"len"`
	SHA string `json:"sha"`
}

type fragCase struct {
	MaxPDU uint32    `json:"max_pdu"`
	DSLen  int       `json:"ds_len"`
	PDVs   []fragPDV `json:"pdvs"`
}

func TestDifferentialPynetdicomFragmentation(t *testing.T) {
	t.Parallel()

	py := pynetdicomPython(t)
	out, err := exec.Command(py, "-u", "-I", "-c", fragmentPythonScript, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
	var want []fragCase
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "FRAG_JSON ")
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(rest), &want); err != nil {
			t.Fatalf("decode pynetdicom fragmentation: %v", err)
		}
	}
	if len(want) == 0 {
		t.Fatalf("no JSON in pynetdicom output:\n%s", out)
	}

	// Our side uses the same C-STORE-RQ command set and a dataset of the same
	// length with the same content, so the hashes are comparable.
	const (
		ct  = "1.2.840.10008.5.1.4.1.1.2"
		sop = "1.2.3.4.5.6.7.8"
	)
	for _, tc := range want {
		cmd, err := (&dimse.CStoreRQ{
			MessageID: 3, Priority: 2,
			AffectedSOPClassUID: ct, AffectedSOPInstanceUID: sop,
		}).Encode()
		if err != nil {
			t.Fatalf("encode command: %v", err)
		}
		var dataset []byte
		if tc.DSLen > 0 {
			dataset = make([]byte, tc.DSLen)
		}
		pdus, err := pdu.FragmentMessage(1, cmd, dataset, tc.MaxPDU)
		if err != nil {
			t.Fatalf("max=%d ds=%d: fragment: %v", tc.MaxPDU, tc.DSLen, err)
		}
		got := flatten(pdus)
		if len(got) != len(tc.PDVs) {
			t.Errorf("max=%d ds=%d: %d PDVs, pynetdicom sent %d", tc.MaxPDU, tc.DSLen, len(got), len(tc.PDVs))
			continue
		}
		for i := range got {
			g, w := got[i], tc.PDVs[i]
			if g.Ctx != w.Ctx || g.MCH != w.MCH || g.Len != w.Len || g.SHA != w.SHA {
				t.Errorf("max=%d ds=%d: PDV %d differs\n  pynetdicom %+v\n  godicom    %+v",
					tc.MaxPDU, tc.DSLen, i, w, g)
				break
			}
		}
	}
}

func flatten(pdus []*pdu.PDataTF) []fragPDV {
	var out []fragPDV
	for _, p := range pdus {
		for _, pdv := range p.PDVs {
			// Value is the message control header followed by the fragment.
			out = append(out, fragPDV{
				Ctx: pdv.ContextID,
				MCH: pdv.Value[0],
				Len: len(pdv.Value) - 1,
				SHA: sha256Hex(pdv.Value[1:]),
			})
		}
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum)
}
