//go:build companion

package companion

import (
	"context"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) pushSender() (*PushSender, error) {
	if s.config.Push == nil {
		return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	return s.config.Push, nil
}

func (s *Server) GetPushKey(context.Context, *pb.GetPushKeyRequest) (*pb.GetPushKeyResponse, error) {
	p, err := s.pushSender()
	if err != nil {
		return nil, err
	}
	return &pb.GetPushKeyResponse{ServerKey: p.PublicKey()}, nil
}

func (s *Server) RegisterPushTarget(ctx context.Context, request *pb.RegisterPushTargetRequest) (*pb.RegisterPushTargetResponse, error) {
	p, err := s.pushSender()
	if err != nil {
		return nil, err
	}
	if err := p.Register(request.GetTarget()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	// Signing this session out removes the target again.
	if token, ok := sessionToken(ctx); ok {
		s.sessions.bindPush(token, request.GetTarget().GetClientId())
	}
	return &pb.RegisterPushTargetResponse{}, nil
}

func (s *Server) UnregisterPushTarget(_ context.Context, request *pb.UnregisterPushTargetRequest) (*pb.UnregisterPushTargetResponse, error) {
	p, err := s.pushSender()
	if err != nil {
		return nil, err
	}
	return &pb.UnregisterPushTargetResponse{Removed: p.Unregister(request.GetClientId())}, nil
}
