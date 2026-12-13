//go:build client

package core

import (
	"context"
	"time"

	"github.com/Alex4386/scr01tray/internal/mhs"
	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// A client's methods: the SCR01's web API, addresses, versions.
var sessions mhs.Sessions

func init() {
	features = append(features, "client")
	for name, h := range clientHandlers {
		handlers[name] = h
	}
}

var clientHandlers = map[string]handler{
	"alerts.check": func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.CheckAlertsRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		alerts, state := model.Alerts(request.Previous, request.Current, request.Settings, request.State)
		return &pb.CheckAlertsResponse{Alerts: alerts, State: state}, nil
	},
	"address.normalize": func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.NormalizeAddressRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		baseURL, host, ok := model.NormalizeAddress(request.Text)
		return &pb.NormalizeAddressResponse{Valid: ok, BaseUrl: baseURL, Host: host}, nil
	},

	"mhs.fetch": func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.FetchRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return fetch(ctx, request), nil
	},

	"mhs.signOut": func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.SignOutRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if client, err := sessions.Get(request.BaseUrl); err == nil {
			client.SignOut(ctx)
		}
		return &pb.Empty{}, nil
	},

	"mhs.forget": func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.ForgetRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if client := sessions.Forget(request.BaseUrl); client != nil {
			client.SignOut(ctx)
			client.Close()
		}
		return &pb.Empty{}, nil
	},
}

func fetch(ctx context.Context, request *pb.FetchRequest) *pb.FetchResponse {
	client, err := sessions.Get(request.BaseUrl)
	if err != nil {
		return &pb.FetchResponse{Issue: mhs.AsError(err).Issue(), Failed: true}
	}
	result, err := client.Fetch(ctx, request.Password, request.IncludeInfo, time.Now())
	if err != nil {
		return &pb.FetchResponse{Issue: mhs.AsError(err).Issue(), Failed: true}
	}
	status, issue := mhs.Combine(result, request.Previous, request.IncludeInfo)
	return &pb.FetchResponse{Status: status, Issue: issue}
}
