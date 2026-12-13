package ae_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
	"github.com/godicom-dev/gonetdicom/pdu"
)

// endCommandPart pins the two ways a peer can end the command part of a
// message that carries a dataset:
//
//   - the last-fragment bit set on the final command fragment, which is what
//     pynetdicom, DCMTK and this package's own writer do even when a dataset
//     follows, with Command Data Set Type saying that it does; and
//   - the last-fragment bit clear there, with the first data fragment ending
//     the command part.
//
// A reader that accepts only one of them fails against half the field.
func TestReaderAcceptsBothCommandPartEndings(t *testing.T) {
	t.Parallel()

	const sopClass = string(uid.SecondaryCaptureImageStorage)
	const instance = "1.2.3.4.5.6"

	ds := godicom.NewDataset()
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPClassUID"), godicom.VRUI, sopClass))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPInstanceUID"), godicom.VRUI, instance))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PatientID"), godicom.VRLO, "CONFORMANCE"))
	dataset, err := ds.Encode(pdu.ImplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("encode dataset: %v", err)
	}

	command, err := (&dimse.CStoreRQ{
		MessageID:              1,
		Priority:               dimse.PriorityMedium,
		AffectedSOPClassUID:    sopClass,
		AffectedSOPInstanceUID: instance,
	}).Encode()
	if err != nil {
		t.Fatalf("encode C-STORE-RQ: %v", err)
	}

	cases := []struct {
		name       string
		commandMCH byte
	}{
		{"last bit set on the final command fragment", pdu.MCHCommand | pdu.MCHLastFragment},
		{"last bit clear, data fragment ends the command part", pdu.MCHCommand},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := make(chan []byte, 1)
			ln, port := listenLoopback(t)
			serveOn(t, ln, ae.ServerConfig{
				AETitle:                  "CONFORM",
				AcceptedAbstractSyntaxes: []string{sopClass},
				OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
					b, err := io.ReadAll(ev.Stream())
					if err != nil {
						t.Errorf("store handler read: %v", err)
					}
					got <- b
					return dimse.StatusSuccess
				},
			})

			scu, ac := dialRawWith(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "CONFORM", pdu.PresentationContextRQ{
				ID:               1,
				AbstractSyntax:   sopClass,
				TransferSyntaxes: []string{pdu.ImplicitVRLittleEndian},
			})
			if len(ac.PresentationContexts) != 1 || ac.PresentationContexts[0].Result != 0 {
				t.Fatalf("presentation context not accepted: %+v", ac.PresentationContexts)
			}
			pcid := ac.PresentationContexts[0].ID

			writePDV(t, scu.conn, pdu.PDV{
				ContextID: pcid,
				Value:     append([]byte{tc.commandMCH}, command...),
			})
			// Two data fragments so the dataset's own last bit is exercised,
			// not just a single-fragment happy path.
			half := len(dataset) / 2
			writePDV(t, scu.conn, pdu.PDV{
				ContextID: pcid,
				Value:     append([]byte{0}, dataset[:half]...), // data, not last
			})
			writePDV(t, scu.conn, pdu.PDV{
				ContextID: pcid,
				Value:     append([]byte{pdu.MCHLastFragment}, dataset[half:]...),
			})

			if status := readStoreStatus(t, scu); status != dimse.StatusSuccess {
				t.Fatalf("C-STORE-RSP status 0x%04X, want success", status)
			}
			if b := <-got; !bytes.Equal(b, dataset) {
				t.Fatalf("handler received %d bytes, want the %d-byte dataset", len(b), len(dataset))
			}
		})
	}
}

// writePDV writes one P-DATA-TF carrying a single PDV with a caller-chosen
// message control header, which FragmentMessage never does: it always marks
// the final fragment of each part last.
func writePDV(t *testing.T, conn net.Conn, pdv pdu.PDV) {
	t.Helper()
	if err := pdu.Write(conn, &pdu.PDataTF{PDVs: []pdu.PDV{pdv}}); err != nil {
		t.Fatalf("write P-DATA-TF: %v", err)
	}
}
