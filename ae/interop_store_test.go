package ae_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/gonetdicom/ae"
	"github.com/godicom-dev/gonetdicom/dimse"
)

func TestCStoreExternalInterop(t *testing.T) {
	dcmtk, dcm4che := os.Getenv("DCMTK_BIN"), os.Getenv("DCM4CHE_HOME")
	if dcmtk == "" && dcm4che == "" {
		t.Skip("set DCMTK_BIN and/or DCM4CHE_HOME to run external C-STORE tests")
	}
	path, err := filepath.Abs("../pynetdicom/pynetdicom/tests/dicom_files/CTImageStorage.dcm")
	if err != nil {
		t.Fatal(err)
	}
	file, err := godicom.ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts, ok := file.TransferSyntaxUID()
	if !ok {
		t.Fatal("fixture has no transfer syntax")
	}
	class, _ := file.GetString(godicom.MustTag("SOPClassUID"))
	instance, _ := file.GetString(godicom.MustTag("SOPInstanceUID"))
	pixelTag := godicom.MustTag("PixelData")
	pixels, ok := file.GetBytes(pixelTag)
	if !ok || len(pixels) == 0 || class == "" || instance == "" {
		t.Fatal("fixture is missing pixels or SOP UIDs")
	}
	check := func(ds *godicom.Dataset) error {
		got, _ := ds.GetBytes(pixelTag)
		uid, _ := ds.GetString(godicom.MustTag("SOPInstanceUID"))
		sop, _ := ds.GetString(godicom.MustTag("SOPClassUID"))
		if uid != instance || sop != class || !bytes.Equal(got, pixels) {
			return fmt.Errorf("received class %q, instance %q, pixel bytes %d (want %q, %q, %d; bytes equal: %t)", sop, uid, len(got), class, instance, len(pixels), bytes.Equal(got, pixels))
		}
		return nil
	}
	for _, peer := range []struct{ name, dir string }{{"DCMTK", dcmtk}, {"dcm4che", dcm4che}} {
		if peer.dir == "" {
			continue
		}
		t.Run(peer.name, func(t *testing.T) {
			command := func(ctx context.Context, tool string, args ...string) *exec.Cmd {
				if peer.name == "DCMTK" {
					binary := filepath.Join(peer.dir, tool)
					if _, err := os.Stat(binary); os.IsNotExist(err) {
						binary += ".exe"
					}
					return exec.CommandContext(ctx, binary, args...)
				}
				main := "org.dcm4che3.tool." + tool + ".Store" + strings.ToUpper(tool[len("store"):])
				classpath := strings.Join([]string{filepath.Join(peer.dir, "etc", tool), filepath.Join(peer.dir, "lib", "*")}, string(os.PathListSeparator))
				return exec.CommandContext(ctx, "java", append([]string{"-cp", classpath, main}, args...)...)
			}
			t.Run("receive", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					cancel()
					t.Fatal(err)
				}
				received := make(chan error, 1)
				done := make(chan error, 1)
				go func() {
					done <- ae.Serve(ctx, ln, ae.ServerConfig{
						AETitle: "INTEROPSCP", AcceptedAbstractSyntaxes: []string{class}, AcceptedTransferSyntaxes: []string{string(ts)},
						OnCStore: func(_ context.Context, ev ae.StoreEvent) uint16 {
							ds, err := ev.Decode()
							if err == nil && (ev.TransferSyntax != string(ts) || ev.AffectedSOPInstanceUID != instance || ev.AffectedSOPClassUID != class) {
								err = fmt.Errorf("unexpected C-STORE command or transfer syntax: %s / %s / %s", ev.AffectedSOPClassUID, ev.AffectedSOPInstanceUID, ev.TransferSyntax)
							}
							if err == nil {
								err = check(ds)
							}
							received <- err
							if err != nil {
								return 0xC000
							}
							return dimse.StatusSuccess
						},
					})
				}()
				t.Cleanup(func() { cancel(); ln.Close(); <-done })
				args := []string{"-aec", "INTEROPSCP", "127.0.0.1", fmt.Sprint(ln.Addr().(*net.TCPAddr).Port), path}
				if peer.name == "dcm4che" {
					args = []string{"-c", "INTEROPSCP@" + ln.Addr().String(), path}
				}
				output, err := command(ctx, "storescu", args...).CombinedOutput()
				if err != nil {
					t.Fatalf("external storescu: %v\n%s", err, output)
				}
				select {
				case err := <-received:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatalf("no C-STORE received\n%s", output)
				}
			})
			t.Run("send", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				out := t.TempDir()
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				addr, port := ln.Addr().String(), fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
				ln.Close()
				args := []string{"-aet", "INTEROPSCP", "-od", out, port}
				if peer.name == "dcm4che" {
					args = []string{"-b", "INTEROPSCP@" + addr, "--directory", out}
				}
				scp := command(ctx, "storescp", args...)
				log, err := os.CreateTemp(t.TempDir(), "storescp-*.log")
				if err != nil {
					t.Fatal(err)
				}
				defer log.Close()
				scp.Stdout, scp.Stderr = log, log
				if err := scp.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					cancel()
					_ = scp.Wait()
					if t.Failed() {
						output, _ := os.ReadFile(log.Name())
						t.Logf("external storescp output:\n%s", output)
					}
				}()
				for {
					conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
					if err == nil {
						conn.Close()
						break
					}
					select {
					case <-ctx.Done():
						t.Fatalf("external storescp did not listen on %s: %v", addr, ctx.Err())
					case <-time.After(25 * time.Millisecond):
					}
				}
				assoc, err := ae.Dial(ctx, ae.Config{AETitle: "INTEROPSCU", PresentationContexts: []ae.PresentationContext{
					{ID: 1, AbstractSyntax: class, TransferSyntaxes: []string{string(ts)}},
				}}, addr, "INTEROPSCP")
				if err != nil {
					t.Fatal(err)
				}
				contexts := assoc.Contexts()
				if len(contexts) != 1 || contexts[0].TransferSyntax != string(ts) {
					t.Fatalf("unexpected presentation contexts: %+v", contexts)
				}
				rsp, err := assoc.CStore(ctx, ae.StoreRequest{AffectedSOPClassUID: class, AffectedSOPInstanceUID: instance, Data: file.Dataset})
				if err != nil {
					t.Fatal(err)
				}
				if rsp.Status != dimse.StatusSuccess || rsp.AffectedSOPInstanceUID != instance {
					t.Fatalf("unexpected C-STORE response: %+v", rsp)
				}
				if err := assoc.Release(ctx); err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(out)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 1 {
					t.Fatalf("received %d files, want 1", len(entries))
				}
				saved, err := godicom.ReadFile(filepath.Join(out, entries[0].Name()), nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := check(saved.Dataset); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
