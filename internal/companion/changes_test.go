//go:build companion

package companion

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// movingSource reports the battery level it is set to.
type movingSource struct{ level atomic.Int32 }

func (m *movingSource) Status(context.Context) (*pb.AndroidStatus, error) {
	level := m.level.Load()
	return &pb.AndroidStatus{Battery: &pb.Battery{Level: &level}}, nil
}

func (m *movingSource) Messages(context.Context, int) ([]*pb.SmsMessage, error) { return nil, nil }

func TestStatusChangeReachesTheStreamAtOnce(t *testing.T) {
	source := &movingSource{}
	source.level.Store(50)
	page := &fakePage{}
	server, err := Start(Config{
		Source: source, DataDir: t.TempDir(), Addresses: []string{"127.0.0.1:0"}, VerifyPassword: page.verify,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	conn := dial(t, server, server.Fingerprint(), adminPassword)

	ctx, cancel := context.WithTimeout(t.Context(), statusEvery-time.Second)
	defer cancel()
	watch, err := conn.Client.WatchStatus(ctx, &pb.WatchStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil || first.Status.GetBattery().GetLevel() != 50 {
		t.Fatalf("first %v %v", first, err)
	}

	start := time.Now()
	source.level.Store(49)
	server.StatusChanged()
	next, err := watch.Recv()
	if err != nil || next.Status.GetBattery().GetLevel() != 49 {
		t.Fatalf("next %v %v", next, err)
	}
	// A wake takes about settle; the ticker would take statusEvery. Half of that
	// tells them apart and leaves room for a slow runner.
	if waited := time.Since(start); waited > statusEvery/2 {
		t.Errorf("took %v: the change did not wake the stream", waited)
	}
}
