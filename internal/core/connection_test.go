//go:build client

package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

func TestProbeRouter(t *testing.T) {
	defer func(c, i any) {
		probeCertificate = c.(func(context.Context, string) (string, error))
		probeIdentify = i.(func(context.Context, string) (bool, error))
	}(probeCertificate, probeIdentify)

	errNone := errors.New("no answer")
	type half struct {
		fingerprint string
		scr01       bool
		err         error
		delay       time.Duration
		hang        bool
	}
	cases := []struct {
		name   string
		pinned string
		cert   half
		page   half
		want   pb.ProbeOutcome
	}{
		{"page scr01, no pin", "", half{}, half{scr01: true}, pb.ProbeOutcome_PROBE_OUTCOME_SCR01},
		{"page other, no pin", "", half{}, half{}, pb.ProbeOutcome_PROBE_OUTCOME_NOT_SCR01},
		{"nothing, no pin", "", half{}, half{err: errNone}, pb.ProbeOutcome_PROBE_OUTCOME_NO_ANSWER},
		{"pin matches, page silent", "AB", half{fingerprint: "ab"}, half{err: errNone, delay: 50 * time.Millisecond}, pb.ProbeOutcome_PROBE_OUTCOME_SCR01},
		{"pin matches, page hangs", "ab", half{fingerprint: "ab"}, half{hang: true}, pb.ProbeOutcome_PROBE_OUTCOME_SCR01},
		{"other certificate, page scr01", "ab", half{fingerprint: "cd", delay: 50 * time.Millisecond}, half{scr01: true}, pb.ProbeOutcome_PROBE_OUTCOME_NOT_SCR01},
		{"no companion, page scr01", "ab", half{err: errNone}, half{scr01: true}, pb.ProbeOutcome_PROBE_OUTCOME_SCR01},
		{"no companion, nothing", "ab", half{err: errNone}, half{err: errNone}, pb.ProbeOutcome_PROBE_OUTCOME_NO_ANSWER},
		{"companion hangs, page scr01", "ab", half{hang: true}, half{scr01: true}, pb.ProbeOutcome_PROBE_OUTCOME_SCR01},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wait := func(ctx context.Context, h half) error {
				if h.hang {
					<-ctx.Done()
					return ctx.Err()
				}
				select {
				case <-time.After(h.delay):
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			var certCalled atomic.Bool
			probeCertificate = func(ctx context.Context, host string) (string, error) {
				certCalled.Store(true)
				if host != "192.168.1.1" {
					t.Errorf("host %q", host)
				}
				if err := wait(ctx, tc.cert); err != nil {
					return "", err
				}
				return tc.cert.fingerprint, tc.cert.err
			}
			probeIdentify = func(ctx context.Context, base string) (bool, error) {
				if base != "https://192.168.1.1" {
					t.Errorf("base %q", base)
				}
				if err := wait(ctx, tc.page); err != nil {
					return false, err
				}
				return tc.page.scr01, tc.page.err
			}
			start := time.Now()
			got := probeRouter(context.Background(), &pb.ProbeRouterRequest{RouterAddress: "192.168.1.1", Fingerprint: tc.pinned, TimeoutMs: 300})
			if got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
			if time.Since(start) > 2*time.Second {
				t.Errorf("took %v", time.Since(start))
			}
			if tc.pinned == "" && certCalled.Load() {
				t.Error("handshake without a pin")
			}
		})
	}
}

func TestConnectionMethods(t *testing.T) {
	call := func(method string, request, response proto.Message) {
		t.Helper()
		data, _ := proto.Marshal(request)
		result := &pb.CallResult{}
		if err := proto.Unmarshal(Call(method, data), result); err != nil || result.GetError() != "" {
			t.Fatalf("%s: %v %q", method, err, result.GetError())
		}
		if err := proto.Unmarshal(result.GetOk(), response); err != nil {
			t.Fatal(err)
		}
	}
	migrated := &pb.MigrateConnectionsResponse{}
	call("connection.migrate", &pb.LegacyConnectionSettings{ConnectionMode: "remote", RemoteAddress: "scr01.example.ts.net", RouterId: "r", CompanionId: "c"}, migrated)
	normalized := &pb.NormalizeConnectionsResponse{}
	call("connection.normalize", &pb.NormalizeConnectionsRequest{Settings: migrated.GetSettings()}, normalized)
	if len(normalized.GetSettings().GetConnections()) != 2 || len(normalized.GetInvalidIds()) != 0 {
		t.Fatalf("%v", normalized)
	}
	chosen := &pb.ChooseConnectionResponse{}
	call("connection.choose", &pb.ChooseConnectionRequest{Settings: normalized.GetSettings(), Wifi: &pb.WiFiState{LocalLink: true}}, chosen)
	if chosen.GetConnectionId() != "c" || chosen.GetReason() != pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION {
		t.Errorf("%v", chosen)
	}
	address := &pb.NormalizeCompanionAddressResponse{}
	call("address.companion", &pb.NormalizeCompanionAddressRequest{Text: "scr01.example.ts.net", Port: 7000}, address)
	if !address.GetValid() || address.GetAddress() != "scr01.example.ts.net:7000" {
		t.Errorf("%v", address)
	}
}
