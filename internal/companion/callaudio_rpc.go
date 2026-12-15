//go:build companion

package companion

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxPCM bounds one client message of microphone audio.
const maxPCM = 64 << 10

// CallAudio streams the call's far side to a client and its microphone back.
func (s *Server) CallAudio(stream grpc.BidiStreamingServer[pb.CallAudioRequest, pb.CallAudioResponse]) error {
	if s.config.Audio == nil {
		return status.Error(codes.FailedPrecondition, "call audio needs the companion with root")
	}
	ctx := stream.Context()
	// The microphone is read from the start: PCM sent while the join waits for the
	// call is dropped, and a client that goes away ends the wait.
	joinCtx, cancelJoin := context.WithCancel(ctx)
	defer cancelJoin()
	var current atomic.Pointer[listener]
	go func() {
		for {
			request, err := stream.Recv()
			if err != nil {
				if current.Load() == nil {
					cancelJoin()
				}
				return
			}
			l := current.Load()
			if l == nil {
				continue
			}
			pcm := request.GetPcm()
			if len(pcm) > maxPCM {
				pcm = pcm[:maxPCM]
			}
			l.input.Write(pcm)
		}
	}()

	l, err := s.config.Audio.join(joinCtx)
	if errors.Is(err, errCallEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	defer l.leave()
	current.Store(l)

	for {
		select {
		case event := <-l.events:
			if err := stream.Send(event); err != nil {
				return err
			}
		case <-l.done:
			return l.err
		case <-ctx.Done():
			return nil
		}
	}
}

// callSession is one call's voice.Session and who listens to it.
type callSession struct {
	cancel  context.CancelFunc
	helper  *voiceHelper
	session *voice.Session
	mixer   *voice.Mixer
	down    chan voice.Datagram

	mu        sync.Mutex
	status    voice.Status
	listeners map[*listener]struct{}
	// sip is the SIP leg attached to the call, nil when none.
	sip *sipLeg
	// ended: end ran, so a late add (join raced the call's end) ends at once.
	ended  bool
	endErr error
}

// listener is one client's CallAudio stream.
type listener struct {
	session *callSession
	events  chan *pb.CallAudioResponse
	input   *voice.MixerInput
	done    chan struct{}
	err     error
}

func statusEvent(s voice.Status) *pb.CallAudioResponse {
	return &pb.CallAudioResponse{Event: &pb.CallAudioResponse_Status{
		Status: &pb.CallAudioStatus{Media: s.Media, Codec: s.Codec, Detail: s.Detail},
	}}
}

// push queues an event, dropping the oldest when the client falls behind.
func (l *listener) push(event *pb.CallAudioResponse) {
	for {
		select {
		case l.events <- event:
			return
		default:
		}
		select {
		case <-l.events:
		default:
		}
	}
}

// add joins a listener; it hears the current status first.
func (cs *callSession) add() *listener {
	l := &listener{session: cs, events: make(chan *pb.CallAudioResponse, 10), input: cs.mixer.Input(), done: make(chan struct{})}
	cs.mu.Lock()
	if cs.ended {
		l.err = cs.endErr
		close(l.done)
		cs.mu.Unlock()
		return l
	}
	l.push(statusEvent(cs.status))
	cs.listeners[l] = struct{}{}
	cs.mu.Unlock()
	cs.session.SetListening(true)
	return l
}

func (l *listener) leave() {
	cs := l.session
	l.input.Close()
	cs.mu.Lock()
	delete(cs.listeners, l)
	listening := cs.listeningLocked()
	cs.mu.Unlock()
	cs.session.SetListening(listening)
}

// listeningLocked: anyone needs the call's PCM (a client, or a transcoding SIP leg).
// A passed-through SIP leg does not count: the session then sends its frames.
func (cs *callSession) listeningLocked() bool {
	return len(cs.listeners) > 0 || (cs.sip != nil && cs.sip.pcmOn)
}

// end ends every listener's stream: OK with a nil err, when the call ended.
func (cs *callSession) end(err error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.ended, cs.endErr = true, err
	for l := range cs.listeners {
		l.err = err
		close(l.done)
	}
	cs.listeners = map[*listener]struct{}{}
	if leg := cs.sip; leg != nil {
		cs.sip = nil
		leg.endOnce.Do(func() { close(leg.ended) })
	}
}

func (cs *callSession) pcm(pcm []byte) {
	event := &pb.CallAudioResponse{Event: &pb.CallAudioResponse_Pcm{Pcm: pcm}}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for l := range cs.listeners {
		l.push(event)
	}
	// The bridge only copies it into its queue.
	if leg := cs.sip; leg != nil && leg.pcmOn && leg.bridge != nil {
		leg.bridge.PCM(pcm)
	}
}

func (cs *callSession) setStatus(s voice.Status) {
	event := statusEvent(s)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.status = s
	for l := range cs.listeners {
		l.push(event)
	}
}
