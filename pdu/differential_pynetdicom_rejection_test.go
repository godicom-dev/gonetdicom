package pdu_test

// Differential rejection surface against pynetdicom: the same malformed PDUs
// are offered to our reader and to pynetdicom's PDU.decode, and the two
// accept/reject verdicts are compared case by case.
//
// The corpus test proves our decoder survives what a peer really sends. This
// one asks the opposite question: for bytes no conformant peer sends, do the
// two implementations make the same call about them? Agreement is the norm;
// a divergence is either a defect on one side or a policy difference, and a
// policy difference is recorded here with its reason rather than smoothed over.

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godicom-dev/gonetdicom/pdu"
)

// rejectionPythonScript decodes each offered PDU with the class its type byte
// names and reports whether that class accepted it. An unknown type byte is a
// rejection: no pynetdicom PDU class claims it, which is the same verdict our
// reader reaches for an unknown type.
const rejectionPythonScript = `
import json, sys
sys.path.insert(0, "../")
import pynetdicom.pdu as mod

CLASSES = {0x01: "A_ASSOCIATE_RQ", 0x02: "A_ASSOCIATE_AC", 0x03: "A_ASSOCIATE_RJ",
           0x04: "P_DATA_TF", 0x05: "A_RELEASE_RQ", 0x06: "A_RELEASE_RP",
           0x07: "A_ABORT_RQ"}

cases = json.load(open(sys.argv[1], encoding="utf-8"))
out = []
for case in cases:
    data = bytes.fromhex(case["hex"])
    cls_name = CLASSES.get(data[0]) if data else None
    if not cls_name:
        out.append({"name": case["name"], "accepted": False,
                    "detail": "unrecognised PDU type 0x%02x" % (data[0] if data else 0)})
        continue
    pdu = getattr(mod, cls_name)()
    try:
        pdu.decode(data)
        out.append({"name": case["name"], "accepted": True, "detail": ""})
    except Exception as exc:
        out.append({"name": case["name"], "accepted": False,
                    "detail": type(exc).__name__ + ": " + str(exc)})
print("REJ_JSON", json.dumps(out), flush=True)
`

// rejectionPolicyDiff records a case where the two implementations answer
// differently on purpose. The pair of booleans pins which side accepts, so a
// change in either implementation fails the test rather than silently
// redefining the record.
type rejectionPolicyDiff struct {
	ours   bool
	theirs bool
	reason string
}

// rejectionPolicyDiffs records the divergences that are understood and kept. An
// entry is a decision, not an exemption: the test fails if the divergence
// disappears, because then the record is stale.
var rejectionPolicyDiffs = map[string]rejectionPolicyDiff{
	"assoc_rq_declared_too_long": {
		ours:   false,
		theirs: true,
		reason: "pynetdicom recomputes pdu_length from the decoded items and never compares it with the wire field, so it reads a body shorter than declared; our reader trusts the declared length and reports the missing bytes as a read error. Same tolerance as a_associate_ac_user in the corpus test.",
	},
	"release_rq_extra_body": {
		ours:   false,
		theirs: true,
		reason: "A-RELEASE-RQ is exactly 10 bytes, a 4-byte body (PS3.8 9.3.6); pynetdicom's decoder sets a fixed pdu_length of 4 and accepts an 11-byte PDU, while we require the length field and the bytes on the wire to agree.",
	},
	"assoc_rq_unknown_userinfo_subitem": {
		ours:   true,
		theirs: false,
		reason: "PS3.8 D.2 requires an acceptor to ignore unrecognized user-information sub-items and not reject the association; we ignore them, pynetdicom's item-type map raises KeyError for any unknown type. Here the reference implementation is the one that departs from the standard.",
	},
	"assoc_rq_relabelled_ac": {
		ours:   false,
		theirs: true,
		reason: "An A-ASSOCIATE-AC carrying a request presentation-context item (0x20) is an unrecognized PDU parameter for that type and we reject it; pynetdicom decodes variable items through a global item-type map without checking which types the PDU defines, so it accepts the mismatch.",
	},
	"assoc_rq_body_too_short": {
		ours:   false,
		theirs: true,
		reason: "We require an A-ASSOCIATE-RQ to contain the 68 fixed bytes before the variable items (PS3.8 Table 9-11); pynetdicom reads only the fixed fields it uses and takes items from offset 74, so a 60-byte body decodes as an empty item list instead of failing.",
	},
}

type rejectionCase struct {
	name   string
	wantOK bool
	raw    []byte
}

func TestDifferentialPynetdicomRejection(t *testing.T) {
	t.Parallel()

	cases := rejectionCases(t)

	type verdict struct {
		accepted bool
		detail   string
	}
	ours := make(map[string]verdict, len(cases))
	for _, c := range cases {
		_, err := pdu.Read(bytes.NewReader(c.raw))
		v := verdict{accepted: err == nil}
		if err != nil {
			v.detail = err.Error()
		}
		ours[c.name] = v
		if err == nil {
			continue
		}
		// Every rejection should arrive through one of the reader's named
		// paths, not as a panic or a bare string from nowhere.
		if !errors.Is(err, pdu.ErrUndecodable) &&
			!errors.Is(err, pdu.ErrPDUTooLarge) &&
			!errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			t.Errorf("%s: unexpected error class: %v", c.name, err)
		}
	}

	for _, c := range cases {
		if got := ours[c.name].accepted; got != c.wantOK {
			t.Errorf("%s: our reader accepted=%v, the case expects %v (%s)",
				c.name, got, c.wantOK, ours[c.name].detail)
		}
	}

	// pynetdicom gets the same bytes in one process.
	wire := make([]struct {
		Name string `json:"name"`
		Hex  string `json:"hex"`
	}, len(cases))
	for i, c := range cases {
		wire[i].Name = c.name
		wire[i].Hex = hex.EncodeToString(c.raw)
	}
	blob, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal cases: %v", err)
	}
	path := filepath.Join(t.TempDir(), "cases.json")
	if err := os.WriteFile(path, blob, 0o600); err != nil {
		t.Fatalf("write cases: %v", err)
	}

	py := corpusPython(t)
	out, err := exec.Command(py, "-u", "-I", "-c", rejectionPythonScript, path).CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
	theirs := make(map[string]verdict, len(cases))
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "REJ_JSON ")
		if !ok {
			continue
		}
		var report []struct {
			Name     string `json:"name"`
			Accepted bool   `json:"accepted"`
			Detail   string `json:"detail"`
		}
		if err := json.Unmarshal([]byte(rest), &report); err != nil {
			t.Fatalf("decode pynetdicom verdicts: %v", err)
		}
		for _, r := range report {
			theirs[r.Name] = verdict{accepted: r.Accepted, detail: r.Detail}
		}
	}
	if len(theirs) != len(cases) {
		t.Fatalf("pynetdicom answered for %d of %d cases:\n%s", len(theirs), len(cases), out)
	}

	for _, c := range cases {
		o, th := ours[c.name], theirs[c.name]
		diff, recorded := rejectionPolicyDiffs[c.name]
		if recorded {
			if o.accepted == th.accepted {
				t.Errorf("%s: recorded as a difference (ours=%v, pynetdicom=%v) but both now accept=%v",
					c.name, diff.ours, diff.theirs, o.accepted)
				continue
			}
			if o.accepted != diff.ours || th.accepted != diff.theirs {
				t.Errorf("%s: recorded ours=%v pynetdicom=%v, actual ours=%v pynetdicom=%v",
					c.name, diff.ours, diff.theirs, o.accepted, th.accepted)
				continue
			}
			t.Logf("%s: recorded difference (ours=%v, pynetdicom=%v): %s",
				c.name, o.accepted, th.accepted, diff.reason)
			continue
		}
		if o.accepted != th.accepted {
			t.Errorf("%s: verdict differs: godicom accepts=%v (%s); pynetdicom accepts=%v (%s)",
				c.name, o.accepted, o.detail, th.accepted, th.detail)
		}
	}
	for name := range rejectionPolicyDiffs {
		known := false
		for _, c := range cases {
			if c.name == name {
				known = true
				break
			}
		}
		if !known {
			t.Errorf("rejectionPolicyDiffs names %q, which is not a case", name)
		}
	}
}

// rejectionCases builds every offered PDU from a valid encoding, so each
// mutation is the only difference from a byte stream a peer could send.
func rejectionCases(t *testing.T) []rejectionCase {
	t.Helper()

	clone := func(b []byte) []byte { return append([]byte(nil), b...) }
	// fixLen makes the declared PDU length match the bytes present.
	fixLen := func(b []byte) []byte {
		binary.BigEndian.PutUint32(b[2:6], uint32(len(b)-6))
		return b
	}

	rq := mustRejectionEncode(t, &pdu.AAssociateRQ{
		CalledAETitle:  "CALLED",
		CallingAETitle: "CALLING",
		PresentationContexts: []pdu.PresentationContextRQ{{
			ID:               1,
			AbstractSyntax:   pdu.VerificationSOPClass,
			TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
		}},
		UserInformation: pdu.UserInformation{
			MaxLength:                 pdu.DefaultMaxPDULength,
			ImplementationClassUID:    "1.2.3.4",
			ImplementationVersionName: "GODICOM",
		},
	})

	appCtx := rejectionItemOffset(t, rq, 0x10)
	presCtx := rejectionItemOffset(t, rq, 0x20)
	uidAt := bytes.Index(rq, []byte(pdu.VerificationSOPClass))
	if uidAt < 0 {
		t.Fatalf("abstract syntax UID not found in the encoded request")
	}

	pdata := mustRejectionEncode(t, &pdu.PDataTF{PDVs: []pdu.PDV{{
		ContextID: 1,
		// MCH 0x03 = command, last fragment; then the fragment bytes.
		Value: []byte{0x03, 0x01, 0x02, 0x03},
	}}})

	release := mustRejectionEncode(t, &pdu.AReleaseRQ{})
	abort := mustRejectionEncode(t, &pdu.AAbort{})
	rj := mustRejectionEncode(t, &pdu.AAssociateRJ{
		Result: pdu.RejectResultPermanent, Source: pdu.RejectSourceServiceUser,
		ReasonDiagnostic: pdu.RejectReasonNoReasonGiven,
	})

	var cases []rejectionCase

	// A-ASSOCIATE-RQ.

	cases = append(cases, rejectionCase{"assoc_rq_ok", true, rq})

	// The type byte relabelled as A-ASSOCIATE-AC while the body stays a
	// request's. The body carries a request presentation-context item (0x20),
	// which an AC does not define, so it is an unrecognized PDU parameter for
	// that type. pynetdicom decodes variable items by a global type map and
	// never checks that the item types belong to the PDU that carried them,
	// so it accepts; we reject. Recorded as a difference.
	b := clone(rq)
	b[0] = 0x02
	cases = append(cases, rejectionCase{"assoc_rq_relabelled_ac", false, b})

	// A complete PDU whose body is too short for the fixed 68 bytes plus items:
	// 60 bytes in total, with the length field adjusted to match.
	cases = append(cases, rejectionCase{"assoc_rq_body_too_short", false,
		fixLen(clone(rq)[:60])})

	// Declared body four bytes longer than the bytes that follow: a reader
	// must not invent the missing tail.
	b = clone(rq)
	binary.BigEndian.PutUint32(b[2:6], uint32(len(b)-6+4))
	cases = append(cases, rejectionCase{"assoc_rq_declared_too_long", false, b})

	// Declared body far larger than the bytes: our reader refuses on the
	// declared size before it reads a body at all.
	cases = append(cases, rejectionCase{"assoc_rq_declared_huge", false,
		[]byte{0x01, 0x00, 0xFF, 0xFF, 0xFF, 0xFF}})

	// An item length that runs past the PDU body.
	b = clone(rq)
	binary.BigEndian.PutUint16(b[appCtx+2:appCtx+4], 0xFFFF)
	cases = append(cases, rejectionCase{"assoc_rq_item_overrun", false, b})

	// A presentation context with no body at all.
	b = clone(rq)
	binary.BigEndian.PutUint16(b[presCtx+2:presCtx+4], 0)
	cases = append(cases, rejectionCase{"assoc_rq_context_zero", false, b})

	// The same presentation context twice: context IDs are unique within an
	// association (PS3.8 7.1.1.2), but decoding is not negotiation.
	item := rq[presCtx : presCtx+4+int(binary.BigEndian.Uint16(rq[presCtx+2:presCtx+4]))]
	b = fixLen(append(clone(rq), item...))
	cases = append(cases, rejectionCase{"assoc_rq_duplicate_context", true, b})

	// No application context item.
	n := 4 + int(binary.BigEndian.Uint16(rq[appCtx+2:appCtx+4]))
	b = fixLen(append(clone(rq[:appCtx]), rq[appCtx+n:]...))
	cases = append(cases, rejectionCase{"assoc_rq_no_application_context", true, b})

	// An unknown top-level item type. The variable items are a closed set
	// (PS3.8 9.3.2) and PS3.8 gives an unrecognized PDU parameter its own
	// A-ABORT, so this is a decode error on both sides.
	b = fixLen(append(clone(rq), 0x99, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00))
	cases = append(cases, rejectionCase{"assoc_rq_unknown_item", false, b})

	// An unknown sub-item inside a presentation context: also a closed set
	// (PS3.8 9.3.2.2 defines abstract-syntax and transfer-syntax sub-items).
	pcEnd := presCtx + 4 + int(binary.BigEndian.Uint16(rq[presCtx+2:presCtx+4]))
	b = clone(rq)
	b = append(b[:pcEnd], append([]byte{0x99, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00}, b[pcEnd:]...)...)
	binary.BigEndian.PutUint16(b[presCtx+2:presCtx+4], binary.BigEndian.Uint16(b[presCtx+2:presCtx+4])+8)
	b = fixLen(b)
	cases = append(cases, rejectionCase{"assoc_rq_unknown_pc_subitem", false, b})

	// An unknown sub-item inside the user information item. Here an acceptor
	// shall ignore it and must not reject the association (PS3.8 D.2), which
	// is the one place the two implementations are expected to disagree: we
	// ignore it; pynetdicom's item-type map raises on any unknown type.
	ui := rejectionItemOffset(t, rq, 0x50)
	uiEnd := ui + 4 + int(binary.BigEndian.Uint16(rq[ui+2:ui+4]))
	b = clone(rq)
	b = append(b[:uiEnd], append([]byte{0x99, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00}, b[uiEnd:]...)...)
	binary.BigEndian.PutUint16(b[ui+2:ui+4], binary.BigEndian.Uint16(b[ui+2:ui+4])+8)
	b = fixLen(b)
	cases = append(cases, rejectionCase{"assoc_rq_unknown_userinfo_subitem", true, b})

	// The abstract syntax UID with a trailing NUL: padding our trim absorbs.
	b = clone(rq)
	padAt := uidAt + len([]byte(pdu.VerificationSOPClass))
	b = append(b[:padAt], append([]byte{0x00}, b[padAt:]...)...)
	asPadded := rejectionItemOffsetIn(t, b, presCtx+4, presCtx+4+int(binary.BigEndian.Uint16(b[presCtx+2:presCtx+4])), 0x30)
	binary.BigEndian.PutUint16(b[asPadded+2:asPadded+4], binary.BigEndian.Uint16(b[asPadded+2:asPadded+4])+1)
	binary.BigEndian.PutUint16(b[presCtx+2:presCtx+4], binary.BigEndian.Uint16(b[presCtx+2:presCtx+4])+1)
	b = fixLen(b)
	cases = append(cases, rejectionCase{"assoc_rq_uid_padded", true, b})

	// The last item cut short, with the declared PDU length following it down
	// so the PDU itself is complete and the item is not.
	b = clone(rq[:len(rq)-5])
	b = fixLen(b)
	cases = append(cases, rejectionCase{"assoc_rq_item_truncated", false, b})

	// P-DATA-TF.

	cases = append(cases, rejectionCase{"pdata_ok", true, pdata})

	b = clone(pdata)
	binary.BigEndian.PutUint32(b[6:10], 0x10000) // PDV longer than the PDU
	cases = append(cases, rejectionCase{"pdata_pdv_overrun", false, b})

	// A P-DATA-TF with no PDVs. There is nothing to carry, but nothing
	// malformed either.
	cases = append(cases, rejectionCase{"pdata_no_pdvs", true,
		[]byte{0x04, 0x00, 0x00, 0x00, 0x00, 0x00}})

	// Message control header bit 0x04 is reserved (PS3.8 9.3.5). Decoding a
	// PDV does not interpret it; the message assembler is where it matters.
	b = clone(pdata)
	b[11] |= 0x04
	cases = append(cases, rejectionCase{"pdata_mch_reserved_bit", true, b})

	// A PDV item too short to hold a context ID and a control header.
	b = clone(pdata)
	binary.BigEndian.PutUint32(b[6:10], 1)
	cases = append(cases, rejectionCase{"pdata_pdv_too_short", false, b})

	// A-RELEASE-RQ with a body where the reserved field is four bytes.

	b = fixLen(append(clone(release), 0x00))
	cases = append(cases, rejectionCase{"release_rq_extra_body", false, b})

	// A-ABORT with a reason the table does not define. Both decoders report
	// the field and leave its meaning to the caller.
	b = clone(abort)
	b[len(b)-1] = 0x05
	cases = append(cases, rejectionCase{"abort_reserved_reason", true, b})

	// A-ASSOCIATE-RJ, valid.
	cases = append(cases, rejectionCase{"rj_ok", true, rj})

	// A PDU type this stack does not define.
	cases = append(cases, rejectionCase{"unknown_type_08", false,
		[]byte{0x08, 0x00, 0x00, 0x00, 0x00, 0x00}})

	return cases
}

func mustRejectionEncode(t *testing.T, p pdu.PDU) []byte {
	t.Helper()
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("encode %T: %v", p, err)
	}
	return b
}

// rejectionItemOffset returns the offset of the first top-level item of type
// typ in an A-ASSOCIATE PDU body.
func rejectionItemOffset(t *testing.T, raw []byte, typ byte) int {
	t.Helper()
	return rejectionItemOffsetIn(t, raw, 74, len(raw), typ)
}

func rejectionItemOffsetIn(t *testing.T, raw []byte, off, end int, typ byte) int {
	t.Helper()
	for off < end {
		if off+4 > end {
			t.Fatalf("truncated item header at %d", off)
		}
		n := int(binary.BigEndian.Uint16(raw[off+2 : off+4]))
		if off+4+n > end {
			t.Fatalf("item 0x%02x at %d runs past %d", raw[off], off, end)
		}
		if raw[off] == typ {
			return off
		}
		off += 4 + n
	}
	t.Fatalf("no item of type 0x%02x", typ)
	return 0
}
