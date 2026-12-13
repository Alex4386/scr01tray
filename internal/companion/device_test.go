//go:build companion

package companion

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/mhs"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// fakeReader stands in for the web page: the signal it is set to, and what it was
// asked with.
type fakeReader struct {
	signal   atomic.Int32
	password atomic.Value
	closed   atomic.Bool
}

func (f *fakeReader) Read(_ context.Context, _, password string, _ bool) (*mhs.Result, error) {
	f.password.Store(password)
	signal := f.signal.Load()
	status := &pb.DeviceStatus{SignalPercent: &signal, SignalCurrent: true, Detailed: password != ""}
	return &mhs.Result{Status: status}, nil
}

func (f *fakeReader) Close() { f.closed.Store(true) }

func TestWatchDeviceReadsThePageWithTheAcceptedPassword(t *testing.T) {
	reader := &fakeReader{}
	reader.signal.Store(60)
	page := &fakePage{}
	server, err := Start(Config{
		Source: fakeSource{}, DataDir: t.TempDir(), Addresses: []string{"127.0.0.1:0"},
		VerifyPassword: page.verify, PageReader: reader,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	conn := dial(t, server, server.Fingerprint(), adminPassword)

	caps, err := conn.Client.GetCapabilities(t.Context(), &pb.GetCapabilitiesRequest{})
	if err != nil || !caps.Capabilities.DeviceReadings {
		t.Fatalf("capabilities %v %v", caps, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	watch, err := conn.Client.WatchDevice(ctx, &pb.WatchDeviceRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil || first.Status.GetSignalPercent() != 60 || !first.Status.Detailed {
		t.Fatalf("first %v %v", first, err)
	}
	if got, _ := reader.password.Load().(string); got != adminPassword {
		t.Fatalf("read with password %q", got)
	}

	start := time.Now()
	reader.signal.Store(35)
	next, err := watch.Recv()
	if err != nil || next.Status.GetSignalPercent() != 35 {
		t.Fatalf("next %v %v", next, err)
	}
	if waited := time.Since(start); waited > pageEvery+500*time.Millisecond {
		t.Errorf("took %v", waited)
	}

	// The last watcher leaves: the companion stops reading and signs out of the page.
	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for !reader.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !reader.closed.Load() {
		t.Error("still reading the page with no one watching")
	}
}
