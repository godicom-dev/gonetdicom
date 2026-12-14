package pdu_test

// Differential corpus test: the PDUs a real pynetdicom ships in its own test
// suite are fed to our decoder and to our encoder, and then mutated. The
// in-package FuzzRead already proves our golden PDUs survive; this adds what
// only a second implementation can provide — the byte-level choices a peer
// actually makes, including ones we would never write ourselves.
//
// The invariant is the same one FuzzRead asserts: whatever decodes must
// re-encode to bytes that decode again to the same PDU, and nothing may panic
// or hang. Mutation makes errors expected, so an error is simply an answer.

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godicom-dev/gonetdicom/pdu"
)

// The script reads pynetdicom's own encoded-PDU fixtures and writes only the
// ones that are network PDUs with a length field that matches their content.
const pduCorpusScript = `
import json, os, sys
sys.path.insert(0, "../")
from pynetdicom.tests import encoded_pdu_items as fx
import pynetdicom.pdu as mod

# The module also holds item-level fragments (application_context,
# role_selection, ...), which are not PDUs.
CLASSES = {0x01: "A_ASSOCIATE_RQ", 0x02: "A_ASSOCIATE_AC", 0x03: "A_ASSOCIATE_RJ",
           0x04: "P_DATA_TF", 0x05: "A_RELEASE_RQ", 0x06: "A_RELEASE_RP",
           0x07: "A_ABORT_RQ"}

outdir = sys.argv[1]
kept, inconsistent, undecodable = [], [], []
for name in dir(fx):
    if name.startswith("_"):
        continue
    data = getattr(fx, name)
    if not isinstance(data, bytes) or not data:
        continue
    cls_name = CLASSES.get(data[0])
    if not cls_name:
        continue
    pdu = getattr(mod, cls_name)()
    try:
        pdu.decode(data)
    except Exception:
        undecodable.append(name)
        continue
    # pynetdicom recomputes pdu_length from the decoded items and never
    # compares it with the wire field. When the two disagree the bytes are not
    # a PDU a peer could have sent consistently: an item boundary falls outside
    # the declared body. Our reader treats that as a framing error rather than
    # repairing it, so those fixtures stay out of the corpus.
    declared = int.from_bytes(data[2:6], "big")
    if pdu.pdu_length != declared or declared + 6 != len(data):
        inconsistent.append(name)
        continue
    open(os.path.join(outdir, name + ".bin"), "wb").write(data)
    kept.append(name)
print("CORPUS_JSON", json.dumps({
    "kept": kept, "inconsistent": inconsistent, "undecodable": undecodable,
}), flush=True)
`

func TestPynetdicomPDUCorpus(t *testing.T) {
	t.Parallel()

	py := corpusPython(t)
	dir := t.TempDir()
	out, err := exec.Command(py, "-u", "-I", "-c", pduCorpusScript, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}

	var report struct {
		Kept         []string `json:"kept"`
		Inconsistent []string `json:"inconsistent"`
		Undecodable  []string `json:"undecodable"`
	}
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "CORPUS_JSON ")
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(rest), &report); err != nil {
			t.Fatalf("decode corpus report: %v", err)
		}
		found = true
	}
	if !found {
		t.Fatalf("no corpus report:\n%s", out)
	}

	// `a_associate_ac_user` is pynetdicom's fixture made by appending a
	// user-identity item to `a_associate_ac` without widening the PDU length
	// field: 204 bytes around a declared body of 184. pynetdicom recomputes
	// pdu_length on decode and never compares it with the wire, so it accepts
	// it; our reader trusts the declared length, so an item boundary inside
	// the extra 14 bytes is a framing error. That is a tolerance difference to
	// name, not a decoder defect.
	//
	// The other entries are fixture-suite artefacts rather than PDUs a peer
	// sends: `presentation_data` is PDV content whose first byte happens to be
	// 0x03, so both decoders read it as a 10-byte A-ASSOCIATE-RJ and ignore
	// the rest; the two `a_associate_rq_called/calling` fixtures are partial
	// requests pynetdicom's own decoder rejects. They are reported, not
	// asserted, so pynetdicom adding fixtures does not fail the test.
	if !containsName(report.Inconsistent, "a_associate_ac_user") {
		t.Errorf("length-inconsistent fixtures = %v; the documented tolerance difference (a_associate_ac_user) is no longer there, so pynetdicom's decode policy or its fixtures changed", report.Inconsistent)
	}
	t.Logf("pynetdicom corpus: %d kept, inconsistent %v, undecodable %v",
		len(report.Kept), report.Inconsistent, report.Undecodable)

	if len(report.Kept) == 0 {
		t.Fatal("empty corpus")
	}

	for _, name := range report.Kept {
		seed, err := os.ReadFile(filepath.Join(dir, name+".bin"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// The seed itself must decode: a corpus we cannot read is a corpus
		// that is not testing us.
		if _, err := pdu.Read(bytes.NewReader(seed)); err != nil {
			t.Fatalf("%s: pynetdicom PDU does not decode: %v\n% x", name, err, seed)
		}
		runMutations(t, name, seed)
	}
}

// containsName reports whether list holds name.
func containsName(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// runMutations applies every truncation, a set of bit flips, and a set of
// length-field corruptions, and checks the shared invariant on each.
func runMutations(t *testing.T, name string, seed []byte) {
	t.Helper()

	check := func(label string, in []byte) {
		t.Helper()
		done := make(chan struct{})
		var pduType byte
		var ok bool
		var encErr error
		var first []byte
		go func() {
			defer close(done)
			p, err := pdu.Read(bytes.NewReader(in))
			if err != nil {
				return
			}
			ok = true
			pduType = p.Type()
			first, encErr = p.Encode()
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: %s hung", name, label)
		}
		if !ok || encErr != nil {
			return
		}
		if pduType != in[0] {
			t.Errorf("%s: %s decoded as type 0x%02x, wire says 0x%02x", name, label, pduType, in[0])
			return
		}
		q, err := pdu.Read(bytes.NewReader(first))
		if err != nil {
			t.Errorf("%s: %s re-reading own encoding: %v\n% x", name, label, err, first)
			return
		}
		second, err := q.Encode()
		if err != nil {
			t.Errorf("%s: %s re-encoding: %v", name, label, err)
			return
		}
		if !bytes.Equal(first, second) {
			t.Errorf("%s: %s does not survive a round trip", name, label)
		}
	}

	for n := 0; n < len(seed); n++ {
		check("truncate@"+itoa(n), seed[:n])
	}
	for n := 0; n < len(seed); n += 7 {
		for _, bit := range []byte{0x01, 0x80} {
			flipped := append([]byte(nil), seed...)
			flipped[n] ^= bit
			check("flip@"+itoa(n), flipped)
		}
	}
	// Length fields are the classic failure: overwrite every 4-byte window
	// that plausibly begins one with 0, 1, and 0xFFFFFFFF.
	for n := 4; n < len(seed)-4; n += 11 {
		for _, v := range []uint32{0, 1, 0xFFFFFFFF} {
			corrupted := append([]byte(nil), seed...)
			corrupted[n] = byte(v >> 24)
			corrupted[n+1] = byte(v >> 16)
			corrupted[n+2] = byte(v >> 8)
			corrupted[n+3] = byte(v)
			check("len@"+itoa(n), corrupted)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// corpusPython returns a Python with pynetdicom, or skips the test.
func corpusPython(t *testing.T) string {
	t.Helper()
	for _, c := range []string{
		"../.interop-venv/Scripts/python.exe",
		"../.interop-venv/bin/python",
		"python3", "python",
	} {
		if err := exec.Command(c, "-I", "-c", "import pynetdicom").Run(); err == nil {
			return c
		}
	}
	t.Skip("differential: no python with pynetdicom (create ../.interop-venv)")
	return ""
}
