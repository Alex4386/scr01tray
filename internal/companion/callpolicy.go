//go:build companion

package companion

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/Alex4386/scr01tray/internal/netmode"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// policyFile, in the data dir, keeps the call policy.
const policyFile = "call-policy.pb"

// PolicyStore keeps the call policy. It outlives servers.
type PolicyStore struct {
	mu     sync.Mutex
	path   string
	p      *pb.CallPolicy
	hooks  map[int]func()
	nextID int
}

// NewPolicyStore loads the policy from dataDir, or starts from the defaults.
func NewPolicyStore(dataDir string) *PolicyStore {
	s := &PolicyStore{p: netmode.DefaultPolicy(), hooks: map[int]func(){}}
	if dataDir == "" {
		return s
	}
	s.path = filepath.Join(dataDir, policyFile)
	if data, err := os.ReadFile(s.path); err == nil {
		loaded := &pb.CallPolicy{}
		if proto.Unmarshal(data, loaded) == nil {
			clampPolicy(loaded)
			s.p = loaded
		}
	}
	return s
}

func clampPolicy(p *pb.CallPolicy) {
	p.AutoAnswerAfterMs = netmode.ClampAutoAnswer(p.AutoAnswerAfterMs)
}

// Get is a copy of the policy; the defaults on a nil store.
func (s *PolicyStore) Get() *pb.CallPolicy {
	if s == nil {
		return netmode.DefaultPolicy()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.Clone(s.p).(*pb.CallPolicy)
}

// Set saves a policy and tells the subscribers. It returns what is now in force.
func (s *PolicyStore) Set(p *pb.CallPolicy) (*pb.CallPolicy, error) {
	if p == nil {
		p = netmode.DefaultPolicy()
	}
	p = proto.Clone(p).(*pb.CallPolicy)
	clampPolicy(p)
	s.mu.Lock()
	if s.path != "" {
		data, err := proto.Marshal(p)
		if err == nil {
			err = writeFileAtomic(s.path, data)
		}
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	s.p = p
	hooks := make([]func(), 0, len(s.hooks))
	for _, hook := range s.hooks {
		hooks = append(hooks, hook)
	}
	s.mu.Unlock()
	for _, hook := range hooks {
		hook()
	}
	return proto.Clone(p).(*pb.CallPolicy), nil
}

// Subscribe calls hook after each Set, until the returned func is called.
func (s *PolicyStore) Subscribe(hook func()) func() {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	s.hooks[id] = hook
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.hooks, id)
	}
}

// writeFileAtomic writes through a temporary file and a rename.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

const needsNewerCompanion = "Needs a newer companion"

func (s *Server) GetCallPolicy(ctx context.Context, _ *pb.GetCallPolicyRequest) (*pb.CallPolicyResponse, error) {
	if !s.callsAvailable(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	if s.config.Policy == nil {
		return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	return &pb.CallPolicyResponse{Policy: s.config.Policy.Get()}, nil
}

func (s *Server) SetCallPolicy(ctx context.Context, request *pb.SetCallPolicyRequest) (*pb.CallPolicyResponse, error) {
	if !s.callsAvailable(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	if s.config.Policy == nil {
		return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	policy, err := s.config.Policy.Set(request.GetPolicy())
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	// The store's hook has re-evaluated auto-answer by now.
	return &pb.CallPolicyResponse{Policy: policy}, nil
}
