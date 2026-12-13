//go:build companion

package companion

import (
	"context"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// networkUnavailable is why there is no network mode in this companion.
func networkUnavailable() string {
	if rootBuild {
		return needsCompanionRoot
	}
	return needsRootBuild
}

func (s *Server) GetNetworkMode(ctx context.Context, _ *pb.GetNetworkModeRequest) (*pb.NetworkModeResponse, error) {
	if s.config.Network != nil {
		return &pb.NetworkModeResponse{Network: s.config.Network.State(ctx)}, nil
	}
	network := &pb.CellularNetwork{
		Mode: pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, Hold: pb.NetworkHold_NETWORK_HOLD_NONE,
		Detail: networkUnavailable(),
	}
	if current, err := s.config.Source.Status(ctx); err == nil {
		network.Access = current.GetRadio().GetAccess()
	}
	return &pb.NetworkModeResponse{Network: network}, nil
}

func (s *Server) SetNetworkMode(ctx context.Context, request *pb.SetNetworkModeRequest) (*pb.NetworkModeResponse, error) {
	if s.config.Network == nil {
		return nil, status.Error(codes.FailedPrecondition, networkUnavailable())
	}
	network, err := s.config.Network.SetMode(ctx, request.GetMode(), request.GetConfirmNrOnly())
	if err != nil {
		return nil, err
	}
	return &pb.NetworkModeResponse{Network: network}, nil
}
