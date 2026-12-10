package ae_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/pixels"
	"github.com/godicom-dev/godicom/uid"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
	dcmstatus "github.com/godicom-dev/gonetdicom/status"
)

// pixelDataset is a 2x2 16-bit monochrome image: small enough to send, and with
// pixel bytes a transcode has to reproduce exactly.
func pixelDataset() *godicom.Dataset {
	ds := godicom.NewDataset()
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPClassUID"), godicom.VRUI, secondaryCaptureSOPClass))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SOPInstanceUID"), godicom.VRUI, "1.2.3.4.5.63"))
	ds.Set(godicom.NewDataElement(godicom.MustTag("Rows"), godicom.VRUS, uint16(2)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("Columns"), godicom.VRUS, uint16(2)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("SamplesPerPixel"), godicom.VRUS, uint16(1)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("BitsAllocated"), godicom.VRUS, uint16(16)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("BitsStored"), godicom.VRUS, uint16(16)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("HighBit"), godicom.VRUS, uint16(15)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PixelRepresentation"), godicom.VRUS, uint16(0)))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PhotometricInterpretation"), godicom.VRCS, "MONOCHROME2"))
	ds.Set(godicom.NewDataElement(godicom.MustTag("PixelData"), godicom.VROW, []byte{1, 0, 2, 0, 3, 0, 4, 0}))
	return ds
}

func nativePixels(t *testing.T) []byte {
	t.Helper()
	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), explicitVR); err != nil {
		t.Fatal(err)
	}
	fd := &godicom.FileDataset{Dataset: pixelDataset(), FileMeta: meta}
	raw, err := fd.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatalf("pixels: %v", err)
	}
	return raw
}

// rleSource compresses the pixel dataset to RLE and decodes it back, which is
// what a requestor holding a stored RLE instance has in hand.
func rleSource(t *testing.T) (want []byte, decoded *godicom.Dataset) {
	t.Helper()
	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), explicitVR); err != nil {
		t.Fatal(err)
	}
	fd := &godicom.FileDataset{Dataset: pixelDataset(), FileMeta: meta}
	want, err := fd.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatalf("pixels: %v", err)
	}
	if err := fd.CompressPixelData(uid.RLELossless); err != nil {
		t.Fatalf("compress: %v", err)
	}
	raw, err := godicom.EncodeDataset(fd.Dataset, uid.RLELossless)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	decoded, err = godicom.DecodeDataset(raw, uid.RLELossless)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return want, decoded
}

// TestCStoreTranscodesRLEToTheNegotiatedSyntax: the stored dataset is RLE, the
// peer accepted only explicit VR little endian, and Data states the stored
// syntax. The pixel data has to be decoded on the way out, not sent as
// encapsulated bytes under a native syntax.
func TestCStoreTranscodesRLEToTheNegotiatedSyntax(t *testing.T) {
	t.Parallel()

	want, decoded := rleSource(t)
	got := make(chan []byte, 1)
	addr := serveSCP(t, ae.ServerConfig{
		AETitle:                  "SYNTAXSCP",
		MaxDatasetSize:           8 << 20,
		AcceptedAbstractSyntaxes: []string{secondaryCaptureSOPClass},
		AcceptedTransferSyntaxes: []string{explicitVR},
		OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
			ds, err := ev.Decode()
			if err != nil {
				t.Errorf("decode: %v", err)
				return dcmstatus.CannotUnderstand
			}
			raw, _ := ds.GetBytes(godicom.MustTag("PixelData"))
			got <- append([]byte(nil), raw...)
			return dimse.StatusSuccess
		},
	})

	assoc := dialStoreSyntaxes(t, addr, explicitVR)
	rsp, err := assoc.CStore(context.Background(), ae.StoreRequest{
		AffectedSOPClassUID:    secondaryCaptureSOPClass,
		AffectedSOPInstanceUID: "1.2.3.4.5.63",
		Data:                   decoded,
		TransferSyntax:         string(uid.RLELossless),
	})
	if err != nil {
		t.Fatalf("CStore: %v", err)
	}
	if rsp.Status != dimse.StatusSuccess {
		t.Fatalf("status = 0x%04x, want success", rsp.Status)
	}
	select {
	case gotPixels := <-got:
		if !bytes.Equal(gotPixels, want) {
			t.Fatalf("pixels differ: % x, want % x", gotPixels, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the store never reached the handler")
	}
}

// TestCStoreTranscodesNativeToTheNegotiatedSyntax is the other direction: the
// stored dataset is native and the peer accepted only RLE. The encoder has to
// compress the frames, and the peer has to decode the same samples back.
func TestCStoreTranscodesNativeToTheNegotiatedSyntax(t *testing.T) {
	t.Parallel()

	want := nativePixels(t)
	got := make(chan []byte, 1)
	addr := serveSCP(t, ae.ServerConfig{
		AETitle:                  "SYNTAXSCP",
		MaxDatasetSize:           8 << 20,
		AcceptedAbstractSyntaxes: []string{secondaryCaptureSOPClass},
		AcceptedTransferSyntaxes: []string{string(uid.RLELossless)},
		OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
			ds, err := ev.Decode()
			if err != nil {
				t.Errorf("decode: %v", err)
				return dcmstatus.CannotUnderstand
			}
			meta := godicom.NewFileMetaDataset()
			if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), ev.TransferSyntax); err != nil {
				t.Errorf("meta: %v", err)
				return dcmstatus.CannotUnderstand
			}
			fd := &godicom.FileDataset{Dataset: ds, FileMeta: meta}
			raw, err := fd.PixelBytes(pixels.WithRaw(true))
			if err != nil {
				t.Errorf("pixels: %v", err)
				return dcmstatus.CannotUnderstand
			}
			got <- raw
			return dimse.StatusSuccess
		},
	})

	assoc := dialStoreSyntaxes(t, addr, string(uid.RLELossless))
	rsp, err := assoc.CStore(context.Background(), ae.StoreRequest{
		AffectedSOPClassUID:    secondaryCaptureSOPClass,
		AffectedSOPInstanceUID: "1.2.3.4.5.63",
		Data:                   pixelDataset(),
		TransferSyntax:         explicitVR,
	})
	if err != nil {
		t.Fatalf("CStore: %v", err)
	}
	if rsp.Status != dimse.StatusSuccess {
		t.Fatalf("status = 0x%04x, want success", rsp.Status)
	}
	select {
	case gotPixels := <-got:
		if !bytes.Equal(gotPixels, want) {
			t.Fatalf("pixels differ: % x, want % x", gotPixels, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the store never reached the handler")
	}
}
