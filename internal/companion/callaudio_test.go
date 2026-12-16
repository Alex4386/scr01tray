//go:build companion

package companion

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/rtprelay"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const readyProbe = `overlay=true
ims=100
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="true" />
registered=1
`

// journal records, in order, what the fakes saw.
type journal struct {
	mu      sync.Mutex
	entries []string
}

func (j *journal) add(entry string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, entry)
}

func (j *journal) list() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.entries...)
}

func (j *journal) has(entry string) bool {
	for _, e := range j.list() {
		if e == entry {
			return true
		}
	}
	return false
}

func (j *journal) index(entry string) int {
	for i, e := range j.list() {
		if e == entry {
			return i
		}
	}
	return -1
}

// fakeVoiceHelper answers like the helper: hello, then a state for each arm or disarm.
type fakeVoiceHelper struct {
	journal      *journal
	armedAtStart bool
	// armError, when set, is why each arm fails.
	armError    string
	out         *rtprelay.Writer
	stdinClosed chan struct{}
	ready       chan struct{}
}

func (f *fakeVoiceHelper) start(context.Context, string) (*rtprelay.Client, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	f.out = rtprelay.NewWriter(outW)
	f.stdinClosed = make(chan struct{})
	close(f.ready)
	go func() {
		_ = f.out.Write(rtprelay.KindHello, 0, rtprelay.Hello{Armed: f.armedAtStart, ResetProp: true}.Encode())
		for {
			frame, err := rtprelay.ReadFrame(inR)
			if err != nil {
				close(f.stdinClosed)
				_ = outW.Close()
				return
			}
			f.journal.add(string(frame.Kind))
			switch frame.Kind {
			case rtprelay.KindUplink:
				f.journal.add("uplink")
			case rtprelay.KindArm:
				if f.armError != "" {
					_ = f.out.Write(rtprelay.KindError, 0, []byte("arm: "+f.armError))
					_ = f.out.Write(rtprelay.KindProp, 0, []byte{0})
					continue
				}
				_ = f.out.Write(rtprelay.KindProp, 0, []byte{1})
			case rtprelay.KindDisarm:
				_ = f.out.Write(rtprelay.KindProp, 0, []byte{0})
			}
		}
	}()
	return rtprelay.NewClient(inW, outR), nil
}

type fakeAudioCodec struct {
	journal *journal
	encoder bool
}

func (c fakeAudioCodec) Process([]byte) ([][]byte, error) {
	if c.encoder {
		return [][]byte{voice.Frame{Type: 2, Good: true, Data: make([]byte, 32)}.Storage()}, nil
	}
	return [][]byte{bytes.Repeat([]byte{0x22}, voice.FramePCMBytes)}, nil
}

func (c fakeAudioCodec) Close() error { return nil }

type fakeAudioCodecs struct{ journal *journal }

func (f fakeAudioCodecs) Decoder() (voice.Codec, error) {
	f.journal.add("decoder")
	return fakeAudioCodec{journal: f.journal}, nil
}

func (f fakeAudioCodecs) Encoder(int) (voice.Codec, error) {
	f.journal.add("encoder")
	return fakeAudioCodec{journal: f.journal, encoder: true}, nil
}

type engine struct {
	audio  *CallAudio
	root   *atomic.Bool
	helper *fakeVoiceHelper
	log    *journal
	shell  *journal
}

func shortTimes(t *testing.T) {
	saved := []time.Duration{firstPass, helperRetry, helloWait, joinWait}
	firstPass, helperRetry, helloWait, joinWait = 10*time.Millisecond, 10*time.Millisecond, time.Second, time.Second
	t.Cleanup(func() { firstPass, helperRetry, helloWait, joinWait = saved[0], saved[1], saved[2], saved[3] })
}

func newEngine(t *testing.T, armedAtStart bool, seed *pb.Call, options ...func(*AudioConfig)) *engine {
	t.Helper()
	shortTimes(t)
	e := &engine{root: &atomic.Bool{}, log: &journal{}, shell: &journal{}}
	e.root.Store(true)
	e.helper = &fakeVoiceHelper{journal: e.log, armedAtStart: armedAtStart, ready: make(chan struct{})}
	cfg := AudioConfig{
		Codecs: fakeAudioCodecs{journal: e.log},
		Helper: "libscr01pty.so",
		Shell: func(_ context.Context, command string) (string, error) {
			e.shell.add(command)
			if command == voice.ProbeCommand {
				return readyProbe, nil
			}
			return "", nil
		},
		Root:        func(context.Context) bool { return e.root.Load() },
		StartHelper: e.helper.start,
		Every:       time.Hour,
		// Set before the first pass, which comes after only firstPass.
		Call: seed,
	}
	for _, option := range options {
		option(&cfg)
	}
	e.audio = NewCallAudio(cfg)
	t.Cleanup(e.audio.Stop)
	return e
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *engine) ready(t *testing.T) {
	t.Helper()
	waitFor(t, "ready", func() bool { ok, _ := e.audio.Ready(); return ok })
}

func call(state pb.Call_State) *pb.Call { return &pb.Call{State: state} }

func TestCallAudioSetsUpWhileIdle(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	encoder, decoder, k, a := e.log.index("encoder"), e.log.index("decoder"), e.log.index("k"), e.log.index("a")
	if encoder < 0 || decoder < encoder || k < decoder || a < k {
		t.Fatalf("order: %v", e.log.list())
	}
	if !e.shell.has(voice.ProbeCommand) {
		t.Error("no probe")
	}
}

func TestCallAudioWaitsForTheCallToEnd(t *testing.T) {
	e := newEngine(t, false, call(pb.Call_STATE_RINGING))
	<-e.helper.ready
	time.Sleep(200 * time.Millisecond)
	if e.log.has("a") || len(e.shell.list()) != 0 {
		t.Fatalf("set up during a call: %v %v", e.log.list(), e.shell.list())
	}
	e.audio.SetCall(call(pb.Call_STATE_ACTIVE))
	time.Sleep(50 * time.Millisecond)
	if e.log.has("a") || e.log.has("m") {
		t.Fatalf("armed or media on an unarmed call: %v", e.log.list())
	}
	e.audio.SetCall(call(pb.Call_STATE_IDLE))
	e.ready(t)
}

func TestCallAudioMediaFollowsTheCall(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	e.audio.SetCall(call(pb.Call_STATE_ACTIVE))
	waitFor(t, "media on", func() bool { return e.log.has("m") })
	e.audio.mu.Lock()
	running := e.audio.session != nil
	e.audio.mu.Unlock()
	if !running {
		t.Fatal("no session")
	}
	e.audio.SetCall(call(pb.Call_STATE_IDLE))
	waitFor(t, "media off", func() bool { return e.log.has("x") })
}

func TestCallAudioSeededActiveCall(t *testing.T) {
	e := newEngine(t, true, call(pb.Call_STATE_ACTIVE))
	waitFor(t, "media on", func() bool { return e.log.has("m") })
	if e.log.has("a") || len(e.shell.list()) != 0 {
		t.Fatalf("set up during a call: %v", e.log.list())
	}
}

func TestCallAudioRootLost(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	e.root.Store(false)
	e.audio.Recheck()
	waitFor(t, "disarm", func() bool { return e.log.has("d") })
	select {
	case <-e.helper.stdinClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("helper not closed")
	}
	if ok, detail := e.audio.Ready(); ok || detail != noRootDetail() {
		t.Fatalf("%v %q", ok, detail)
	}
}

func startWithAudio(t *testing.T, audio *CallAudio) *Server {
	t.Helper()
	page := &fakePage{}
	server, err := Start(Config{
		Source:         fakeSource{},
		DataDir:        t.TempDir(),
		Addresses:      []string{"127.0.0.1:0"},
		VerifyPassword: page.verify,
		Audio:          audio,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	return server
}

func speechPacket(seq uint16) []byte {
	return voice.Packet{PayloadType: 100, Seq: seq, Timestamp: uint32(seq) * 320, SSRC: 5,
		Payload: voice.PackOctetAligned(voice.NoRequest, []voice.Frame{{Type: 2, Good: true, Data: make([]byte, 32)}})}.Marshal()
}

func TestCallAudioStream(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	server := startWithAudio(t, e.audio)
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	caps, err := companionclient.Capabilities(t.Context(), conn)
	if err != nil || !caps.CallAudio || caps.CallAudioDetail != "" {
		t.Fatalf("capabilities: %v %v", caps, err)
	}

	e.audio.SetCall(call(pb.Call_STATE_ACTIVE))
	stream, err := conn.Client.CallAudio(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || first.GetStatus() == nil {
		t.Fatalf("first: %v %v", first, err)
	}
	for seq := uint16(1); seq <= 5; seq++ {
		_ = e.helper.out.Write(rtprelay.KindPacket, 1230, speechPacket(seq))
	}
	_ = stream.Send(&pb.CallAudioRequest{Pcm: make([]byte, 3*voice.FramePCMBytes)})
	for {
		reply, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if pcm := reply.GetPcm(); pcm != nil {
			if len(pcm) != voice.FramePCMBytes || pcm[0] != 0x22 {
				t.Fatalf("pcm %d", len(pcm))
			}
			break
		}
	}
	waitFor(t, "uplink", func() bool { return e.log.has("uplink") })

	e.audio.SetCall(call(pb.Call_STATE_IDLE))
	for {
		_, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ended with %v", err)
		}
	}
}

func TestCallAudioNotReady(t *testing.T) {
	e := newEngine(t, false, nil)
	e.root.Store(false)
	waitFor(t, "no root", func() bool { _, detail := e.audio.Ready(); return detail == noRootDetail() })
	for _, audio := range []*CallAudio{e.audio, nil} {
		server := startWithAudio(t, audio)
		conn := dial(t, server, server.Fingerprint(), adminPassword)
		stream, err := conn.Client.CallAudio(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = stream.Recv()
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("want FailedPrecondition, got %v", err)
		}
		if audio != nil && !strings.Contains(err.Error(), "VoLTE setup not applied") {
			t.Errorf("detail: %v", err)
		}
	}
}

func TestCallSessionAddAfterEnd(t *testing.T) {
	cs := &callSession{mixer: voice.NewMixer(), listeners: map[*listener]struct{}{},
		session: voice.NewSession(nil, nil, voice.NewMixer(), nil, nil)}
	cs.end(nil)
	l := cs.add()
	select {
	case <-l.done:
	default:
		t.Fatal("a listener added after the end waits forever")
	}
	l.leave()
}

func TestCallAudioRootCheckFailsDuringCall(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	e.audio.SetCall(call(pb.Call_STATE_ACTIVE))
	waitFor(t, "media on", func() bool { return e.log.has("m") })
	e.root.Store(false)
	e.audio.Recheck()
	select {
	case <-e.helper.stdinClosed:
		t.Fatal("helper closed during the call")
	case <-time.After(200 * time.Millisecond):
	}
	e.audio.mu.Lock()
	running := e.audio.session != nil
	e.audio.mu.Unlock()
	if !running || e.log.has("d") {
		t.Fatalf("call audio cut: %v", e.log.list())
	}
}

func TestCallAudioSaysWhyArmingFails(t *testing.T) {
	shortTimes(t)
	root := &atomic.Bool{}
	root.Store(true)
	helper := &fakeVoiceHelper{journal: &journal{}, armError: "resetprop missing", ready: make(chan struct{})}
	audio := NewCallAudio(AudioConfig{
		Codecs: fakeAudioCodecs{journal: &journal{}},
		Helper: "libscr01pty.so",
		Shell: func(_ context.Context, command string) (string, error) {
			if command == voice.ProbeCommand {
				return readyProbe, nil
			}
			return "", nil
		},
		Root:        func(context.Context) bool { return root.Load() },
		StartHelper: helper.start,
		Every:       time.Hour,
	})
	t.Cleanup(audio.Stop)
	waitFor(t, "the reason", func() bool { _, detail := audio.Ready(); return strings.Contains(detail, "resetprop") })
}

func TestCallAudioJoinWhileRinging(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	e.audio.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true})
	if !e.audio.Carries() {
		t.Fatal("a ringing call on a ready engine is not carried")
	}
	joined := make(chan *listener, 1)
	go func() {
		l, err := e.audio.join(t.Context())
		if err != nil {
			t.Error(err)
		}
		joined <- l
	}()
	waitFor(t, "waiting", func() bool { return e.audio.Waiting() == 1 })
	select {
	case <-joined:
		t.Fatal("joined before the call was answered")
	case <-time.After(50 * time.Millisecond):
	}
	e.audio.SetCall(call(pb.Call_STATE_ACTIVE))
	select {
	case l := <-joined:
		if l == nil {
			t.Fatal("no listener")
		}
		l.leave()
	case <-time.After(2 * time.Second):
		t.Fatal("not joined once active")
	}
	if e.audio.Waiting() != 0 {
		t.Errorf("waiting %d", e.audio.Waiting())
	}
}

func TestCallAudioStreamWhileRingingEndsWithTheCall(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	server := startWithAudio(t, e.audio)
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	e.audio.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true})
	stream, err := conn.Client.CallAudio(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// More microphone audio than gRPC's window: it is read and dropped while waiting.
	sent := make(chan error, 1)
	go func() {
		for i := 0; i < 300; i++ {
			if err := stream.Send(&pb.CallAudioRequest{Pcm: make([]byte, voice.FramePCMBytes)}); err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("microphone audio not drained while waiting")
	}
	waitFor(t, "waiting", func() bool { return e.audio.Waiting() == 1 })
	e.audio.SetCall(call(pb.Call_STATE_IDLE))
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
	if e.log.has("uplink") {
		t.Error("audio from before the call went up")
	}
}

func TestCallAudioPreparingHoldsOffSetup(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	e.audio.SetPreparing(true)
	if e.audio.idle() {
		t.Fatal("idle while preparing")
	}
	before := len(e.shell.list())
	e.audio.Recheck()
	time.Sleep(100 * time.Millisecond)
	if len(e.shell.list()) != before {
		t.Fatalf("set up while preparing: %v", e.shell.list()[before:])
	}
	e.audio.SetPreparing(false)
	waitFor(t, "a pass after preparing", func() bool { return len(e.shell.list()) > before })
}

// A call that rings while a setup pass runs keeps the last pass's result: the call
// is not taken for one without call audio.
func TestCallAudioPassCutShortByARing(t *testing.T) {
	e := newEngine(t, false, nil)
	e.ready(t)
	var ring atomic.Bool
	var rang atomic.Bool
	e.audio.cfg.Shell = func(_ context.Context, command string) (string, error) {
		e.shell.add(command)
		if command == voice.ProbeCommand && ring.Load() {
			if !rang.Swap(true) {
				// The phone rings just as the probe finds a switch to fix.
				e.audio.SetCall(call(pb.Call_STATE_RINGING))
			}
			return "overlay=true\nims=100\n<boolean name=\"enableIms\" value=\"true\" />\n<boolean name=\"enableServiceVolte\" value=\"false\" />\n", nil
		}
		return readyProbe, nil
	}
	e.audio.setup.shell = e.audio.cfg.Shell
	ring.Store(true)
	e.audio.Recheck()
	waitFor(t, "the ring", rang.Load)
	time.Sleep(100 * time.Millisecond)
	if ok, detail := e.audio.Ready(); !ok {
		t.Fatalf("not ready after a pass cut short: %q", detail)
	}
	if e.shell.has(voice.IMSSwitchFixCommand("100")) {
		t.Fatal("Samsung IMS restarted while ringing")
	}
}

// The SMS steps run without the voice helper, and after call audio is armed.
func TestCallAudioRunsTheSMSStepsWithoutTheHelper(t *testing.T) {
	shortTimes(t)
	ran := make(chan bool, 4)
	shell := func(_ context.Context, command string) (string, error) {
		if command == voice.ProbeCommand {
			return readyProbe, nil
		}
		return "", nil
	}
	audio := NewCallAudio(AudioConfig{
		Codecs: fakeAudioCodecs{journal: &journal{}},
		Helper: "libscr01pty.so",
		Shell:  shell,
		Root:   func(context.Context) bool { return true },
		StartHelper: func(context.Context, string) (*rtprelay.Client, error) {
			return nil, errors.New("exec format error")
		},
		Every: time.Hour,
		AfterSetup: func(context.Context, func() bool, bool, string) {
			select {
			case ran <- true:
			default:
			}
		},
	})
	t.Cleanup(audio.Stop)
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the SMS steps did not run without the helper")
	}

	log := &journal{}
	helper := &fakeVoiceHelper{journal: log, ready: make(chan struct{})}
	armedFirst := make(chan bool, 1)
	var withHelper *CallAudio
	withHelper = NewCallAudio(AudioConfig{
		Codecs:      fakeAudioCodecs{journal: log},
		Helper:      "libscr01pty.so",
		Shell:       shell,
		Root:        func(context.Context) bool { return true },
		StartHelper: helper.start,
		Every:       time.Hour,
		AfterSetup: func(context.Context, func() bool, bool, string) {
			select {
			case armedFirst <- log.index("a") >= 0:
			default:
			}
		},
	})
	t.Cleanup(withHelper.Stop)
	select {
	case first := <-armedFirst:
		if !first {
			t.Fatalf("the SMS steps ran before arming: %v", log.list())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the SMS steps did not run")
	}
}

func TestNoRootDetailSaysVoLTE(t *testing.T) {
	detail := noRootDetail()
	if !strings.Contains(detail, "VoLTE setup not applied") {
		t.Fatalf("detail = %q", detail)
	}
	if rootBuild && !strings.Contains(detail, "KernelSU") {
		t.Fatalf("root build detail = %q", detail)
	}
}

func TestProbeLine(t *testing.T) {
	got := probeLine(voice.ParseProbe(readyProbe + "cinsha=" + voice.OurSMSCinnamonSHA + "\nsmscap=true\n"))
	want := "overlay=true variant=ours-sms smscap=true ims=true volte=true imsRunning=true registered=true"
	if got != want {
		t.Fatalf("probeLine = %q, want %q", got, want)
	}
	if got := probeLine(voice.Probe{}); got != "overlay=false variant=unknown smscap=false ims=false volte=false imsRunning=false registered=false" {
		t.Fatalf("empty probeLine = %q", got)
	}
	if strings.Contains(got, "100") {
		t.Fatalf("probeLine has the IMS pid: %q", got)
	}
	for sha, want := range map[string]string{
		voice.StockCinnamonSHA: "stock", voice.OurCinnamonSHA: "ours",
		voice.OurSMSCinnamonSHA: "ours-sms", strings.Repeat("0", 64): "other",
	} {
		if got := overlayVariant(sha); got != want {
			t.Errorf("overlayVariant(%s) = %q, want %q", sha[:8], got, want)
		}
	}
}
