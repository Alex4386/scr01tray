//go:build companion

package companion

import (
	"context"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) sip() (*SIP, error) {
	if s.config.SIP == nil {
		return nil, status.Error(codes.FailedPrecondition, "SIP needs the companion's root build")
	}
	return s.config.SIP, nil
}

func (s *Server) GetSip(ctx context.Context, _ *pb.GetSipRequest) (*pb.SipResponse, error) {
	service, err := s.sip()
	if err != nil {
		return nil, err
	}
	return &pb.SipResponse{State: service.State(ctx)}, nil
}

func (s *Server) SetSip(ctx context.Context, request *pb.SetSipRequest) (*pb.SipResponse, error) {
	service, err := s.sip()
	if err != nil {
		return nil, err
	}
	state, err := service.Set(ctx, request.GetSettings())
	if err != nil {
		return nil, err
	}
	return &pb.SipResponse{State: state}, nil
}

func (s *Server) RemoveSipRegistration(_ context.Context, request *pb.RemoveSipRegistrationRequest) (*pb.RemoveSipRegistrationResponse, error) {
	service, err := s.sip()
	if err != nil {
		return nil, err
	}
	if !service.RemoveRegistration(request.GetId()) {
		return nil, status.Error(codes.NotFound, "no such registration")
	}
	return &pb.RemoveSipRegistrationResponse{}, nil
}
