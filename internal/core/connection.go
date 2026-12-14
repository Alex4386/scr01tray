//go:build client

package core

import (
	"context"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/mhs"
	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Saved connections: connection.choose, connection.normalize and connection.migrate
// need no network (model/connection.go); connection.probe asks the router address
// whether the SCR01 is there.

func init() {
	handlers["connection.choose"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.ChooseConnectionRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return model.ChooseConnection(request), nil
	}
	handlers["connection.normalize"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.NormalizeConnectionsRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		settings, invalid := model.NormalizeConnections(request.GetSettings())
		return &pb.NormalizeConnectionsResponse{Settings: settings, InvalidIds: invalid}, nil
	}
	handlers["connection.migrate"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.LegacyConnectionSettings{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return &pb.MigrateConnectionsResponse{Settings: model.MigrateConnections(request)}, nil
	}
	handlers["connection.probe"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.ProbeRouterRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return &pb.ProbeRouterResponse{Outcome: probeRouter(ctx, request)}, nil
	}
}

// defaultProbeTimeout bounds a whole probe when the request gives none.
const defaultProbeTimeout = 1500 * time.Millisecond

// The probe's two halves; tests replace them.
var (
	probeCertificate = companionclient.Certificate
	probeIdentify    = mhs.Identify
)

// probeRouter: is the SCR01 at this router address? Sends no password: (a) a TLS
// handshake with the companion's port when a certificate is pinned, (b) one request to
// the page's public endpoint. A companion answering with another certificate means not
// ours, whatever the page says: another SCR01 or Galaxy hotspot at the same address
// must not get the password. The pinned certificate means ours. Otherwise the page
// decides: an SCR01's page, something else, or no answer.
func probeRouter(ctx context.Context, request *pb.ProbeRouterRequest) pb.ProbeOutcome {
	baseURL, host, ok := model.NormalizeAddress(request.GetRouterAddress())
	if !ok {
		return pb.ProbeOutcome_PROBE_OUTCOME_NO_ANSWER
	}
	timeout := defaultProbeTimeout
	if ms := request.GetTimeoutMs(); ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel() // stops the half still running once the outcome is known

	type certResult struct {
		fingerprint string
		err         error
	}
	type pageResult struct {
		scr01 bool
		err   error
	}
	certificate, identify := probeCertificate, probeIdentify
	pinned := strings.TrimSpace(request.GetFingerprint())
	// Buffered, so a half that answers after the outcome is known never blocks. The
	// loop below waits on certs and pages, and sets each to nil once it is done with it.
	var certs <-chan certResult
	if pinned != "" {
		out := make(chan certResult, 1)
		certs = out
		go func() {
			fingerprint, err := certificate(ctx, host)
			out <- certResult{fingerprint, err}
		}()
	}
	pageOut := make(chan pageResult, 1)
	var pages <-chan pageResult = pageOut
	go func() {
		scr01, err := identify(ctx, baseURL)
		pageOut <- pageResult{scr01, err}
	}()

	var page *pageResult
	for certs != nil || page == nil {
		select {
		case cert := <-certs:
			certs = nil
			if cert.err == nil {
				if strings.EqualFold(cert.fingerprint, pinned) {
					return pb.ProbeOutcome_PROBE_OUTCOME_SCR01
				}
				return pb.ProbeOutcome_PROBE_OUTCOME_NOT_SCR01
			}
		case got := <-pages:
			page = &got
			pages = nil
		case <-ctx.Done():
			// Both halves stop with the context; whatever has not answered counts as
			// no answer.
			certs = nil
			if page == nil {
				page = &pageResult{err: ctx.Err()}
			}
		}
	}
	switch {
	case page.err != nil:
		return pb.ProbeOutcome_PROBE_OUTCOME_NO_ANSWER
	case page.scr01:
		return pb.ProbeOutcome_PROBE_OUTCOME_SCR01
	default:
		return pb.ProbeOutcome_PROBE_OUTCOME_NOT_SCR01
	}
}
