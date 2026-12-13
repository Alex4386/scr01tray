//go:build companion

package core

import (
	"context"
	"errors"
	"log"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/companion"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// The companion app's methods (host.proto): it runs the server in its own process.

var host struct {
	sync.Mutex
	ask    HostFunc
	server *companion.Server
	// lastCall is the call as the app last reported it, for each new server and the
	// audio engine: a restart mid-call keeps the call.
	lastCall *pb.Call
	// audio is the call audio engine, made at the first start with root support.
	audio *companion.CallAudio
	// network is the network mode and the LTE hold for calls, made like audio.
	network *companion.Network
	// policy is the call policy, made at the first start.
	policy *companion.PolicyStore
}

// hostAddresses, when set, is where the server listens (tests); nil means the
// SCR01's Wi‑Fi side.
var hostAddresses []string

// SetHost sets, or with nil clears, what answers the library's questions to the app.
func SetHost(ask HostFunc) {
	host.Lock()
	host.ask = ask
	host.Unlock()
}

func askHost(op pb.HostOp, request, response proto.Message) error {
	host.Lock()
	ask := host.ask
	host.Unlock()
	if ask == nil {
		return errors.New("the app has not set its host")
	}
	var in []byte
	if request != nil {
		var err error
		if in, err = proto.Marshal(request); err != nil {
			return err
		}
	}
	out, err := ask(op, in)
	if err != nil || response == nil {
		return err
	}
	return proto.Unmarshal(out, response)
}

// appSource reads status with shell commands (dumpsys needs the DUMP permission,
// which installing over ADB grants) and messages through the app.
type appSource struct{ shell companion.ShellSource }

func (s appSource) Status(ctx context.Context) (*pb.AndroidStatus, error) {
	return s.shell.Status(ctx)
}

func (s appSource) Messages(ctx context.Context, limit int) ([]*pb.SmsMessage, error) {
	response := &pb.HostMessagesResponse{}
	err := askHost(pb.HostOp_HOST_OP_MESSAGES, &pb.HostMessagesRequest{Limit: int32(limit)}, response)
	if err == nil {
		return response.Messages, nil
	}
	// With root, `content query` works where the app's own access does not.
	if companion.HasRoot(ctx) {
		return s.shell.Messages(ctx, limit)
	}
	return nil, err
}

// Clients: the hotspot's clients, through the shell (as root, ip neigh says who is
// there now).
func (s appSource) Clients(ctx context.Context) (*pb.HotspotClients, error) {
	return s.shell.Clients(ctx)
}

// Usage: mobile data Android counted, through the app's NetworkStatsManager.
func (s appSource) Usage(_ context.Context, windows []*pb.UsageWindowRequest) ([]int64, error) {
	response := &pb.HostUsageResponse{}
	if err := askHost(pb.HostOp_HOST_OP_USAGE, &pb.HostUsageRequest{Windows: windows}, response); err != nil {
		return nil, err
	}
	return response.Bytes, nil
}

func ptyHelper(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "libscr01pty.so")
}

// appCalls is the SCR01's phone, through the app's TelecomManager.
type appCalls struct{}

func (appCalls) Available(context.Context) (bool, []string) {
	response := &pb.HostCallsResponse{}
	if askHost(pb.HostOp_HOST_OP_CALLS, &pb.Empty{}, response) != nil {
		return false, nil
	}
	return response.Available, response.Missing
}

func (appCalls) End(context.Context) (bool, error) {
	response := &pb.HostEndCallResponse{}
	if err := askHost(pb.HostOp_HOST_OP_END_CALL, &pb.Empty{}, response); err != nil {
		return false, err
	}
	return response.Ended, nil
}

func (appCalls) Answer(context.Context) (bool, error) {
	response := &pb.HostAnswerCallResponse{}
	if err := askHost(pb.HostOp_HOST_OP_ANSWER_CALL, &pb.Empty{}, response); err != nil {
		return false, err
	}
	return response.Answered, nil
}

func (appCalls) VoiceCapable(context.Context) bool {
	response := &pb.HostCallsResponse{}
	return askHost(pb.HostOp_HOST_OP_CALLS, &pb.Empty{}, response) == nil && response.VoiceCapable
}

func (appCalls) Log(_ context.Context, limit int) ([]*pb.CallLogEntry, error) {
	response := &pb.HostCallLogResponse{}
	if err := askHost(pb.HostOp_HOST_OP_CALL_LOG, &pb.HostCallLogRequest{Limit: int32(limit)}, response); err != nil {
		return nil, err
	}
	return response.Calls, nil
}

func (appCalls) Place(_ context.Context, number string) error {
	return askHost(pb.HostOp_HOST_OP_PLACE_CALL, &pb.HostPlaceCallRequest{Number: number}, &pb.Empty{})
}

// companionPackage is the companion app's package, for granting it what ADB would.
const companionPackage = "me.alex4386.utils.scr01tray.companion"

// selfGrant gives the companion, with root, what installing over ADB grants: DUMP for
// dumpsys, the usage-stats app op for the data count, and the SMS permissions.
//
// And it lets clients reach the companion: off Doze's list, so its service keeps
// serving, and its port accepted on its own Wi‑Fi addresses, ahead of the SCR01's
// firewall, which drops what it does not know. Each step is idempotent: this runs at
// every start.
func selfGrant(ctx context.Context) {
	if !companion.HasRoot(ctx) {
		return
	}
	commands := []string{
		"pm grant " + companionPackage + " android.permission.DUMP",
		"appops set " + companionPackage + " GET_USAGE_STATS allow",
		"pm grant " + companionPackage + " android.permission.READ_SMS",
		// Calls: who rings (the number needs READ_CALL_LOG), declining and dialing.
		"pm grant " + companionPackage + " android.permission.READ_PHONE_STATE",
		"pm grant " + companionPackage + " android.permission.READ_CALL_LOG",
		"pm grant " + companionPackage + " android.permission.ANSWER_PHONE_CALLS",
		"pm grant " + companionPackage + " android.permission.CALL_PHONE",
		"cmd deviceidle whitelist +" + companionPackage,
	}
	if server := currentServer(); server != nil {
		for _, address := range server.Addresses() {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				continue
			}
			rule := "INPUT -p tcp -d " + host + " --dport " + port + " -j ACCEPT"
			commands = append(commands, "iptables -w -C "+rule+" 2>/dev/null || iptables -w -I "+rule)
		}
	}
	_, _ = hostShell(ctx, strings.Join(commands, "; "))
}

func boot() (bool, bool) {
	response := &pb.HostBootResponse{}
	if err := askHost(pb.HostOp_HOST_OP_BOOT, nil, response); err != nil {
		return false, false
	}
	return response.AutoStart, response.Verified
}

// install puts an update in place: with su when KernelSU granted it, silently; else
// through Android's installer, which waits for a tap on the SCR01.
func install(path string) (pb.InstallUpdateResponse_Method, error) {
	if !companion.HasRoot(context.Background()) {
		return pb.InstallUpdateResponse_METHOD_INSTALLER,
			askHost(pb.HostOp_HOST_OP_INSTALL, &pb.HostInstallRequest{Path: path}, nil)
	}
	// Installing replaces this process: answer first, then install. The app comes
	// back through MY_PACKAGE_REPLACED.
	go func() {
		time.Sleep(time.Second)
		const staged = "/data/local/tmp/scr01tray-companion-update.apk"
		command := "cp '" + path + "' " + staged + " && chmod 644 " + staged +
			" && pm install -r -g " + staged + "; rm -f " + staged
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if output, err := hostShell(ctx, command); err != nil {
			log.Printf("update failed: %v: %s", err, output)
		}
	}()
	return pb.InstallUpdateResponse_METHOD_ROOT, nil
}

func currentServer() *companion.Server {
	host.Lock()
	defer host.Unlock()
	return host.server
}

func currentAudio() *companion.CallAudio {
	host.Lock()
	defer host.Unlock()
	return host.audio
}

func currentNetwork() *companion.Network {
	host.Lock()
	defer host.Unlock()
	return host.network
}

// radioAccess is what telephony.registry says the radio is on (5G NSA shows there).
func radioAccess(ctx context.Context) pb.RadioAccess {
	status, err := companion.ShellSource{Run: hostShell}.Status(ctx)
	if err != nil {
		return pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED
	}
	return status.GetRadio().GetAccess()
}

// seedCall gives a new server the call the app last reported. host is locked.
func seedCall(server *companion.Server) {
	if host.lastCall != nil {
		server.SetCall(host.lastCall)
	}
}

// hostCodecs are the app's AMR-WB MediaCodecs.
type hostCodecs struct{}

func (hostCodecs) Decoder() (voice.Codec, error) {
	return openHostCodec(pb.HostCodecOpenRequest_KIND_AMR_WB_DECODER, 0)
}

func (hostCodecs) Encoder(bitRate int) (voice.Codec, error) {
	return openHostCodec(pb.HostCodecOpenRequest_KIND_AMR_WB_ENCODER, bitRate)
}

func openHostCodec(kind pb.HostCodecOpenRequest_Kind, bitRate int) (voice.Codec, error) {
	response := &pb.HostCodecOpenResponse{}
	if err := askHost(pb.HostOp_HOST_OP_CODEC_OPEN, &pb.HostCodecOpenRequest{Kind: kind, BitRate: int32(bitRate)}, response); err != nil {
		return nil, err
	}
	return hostCodec{id: response.Id}, nil
}

type hostCodec struct{ id int64 }

func (c hostCodec) Process(in []byte) ([][]byte, error) {
	response := &pb.HostCodecProcessResponse{}
	if err := askHost(pb.HostOp_HOST_OP_CODEC_PROCESS, &pb.HostCodecProcessRequest{Id: c.id, Input: in}, response); err != nil {
		return nil, err
	}
	return response.Output, nil
}

func (c hostCodec) Close() error {
	return askHost(pb.HostOp_HOST_OP_CODEC_CLOSE, &pb.HostCodecCloseRequest{Id: c.id}, nil)
}

func init() {
	features = append(features, "companion")

	handlers["host.start"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostStartRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		host.Lock()
		defer host.Unlock()
		if host.server != nil {
			host.server.Stop()
			host.server = nil
		}
		if rootSupported && host.audio == nil {
			host.audio = companion.NewCallAudio(companion.AudioConfig{
				Codecs:     hostCodecs{},
				Helper:     ptyHelper(request.NativeLibraryDir),
				OverlayAPK: filepath.Join(request.DataDir, "voice-cinnamon.apk"),
				Shell:      hostShell,
				Root:       companion.HasRoot,
			})
			if host.lastCall != nil {
				host.audio.SetCall(host.lastCall)
			}
		}
		if host.policy == nil {
			host.policy = companion.NewPolicyStore(request.DataDir)
		}
		if rootSupported && host.network == nil {
			host.network = companion.NewNetwork(companion.NetworkConfig{
				Shell:   hostShell,
				Root:    companion.HasRoot,
				APK:     request.ApkPath,
				DataDir: request.DataDir,
				Policy:  host.policy,
				Access:  radioAccess,
				Preparing: func(on bool) {
					if audio := currentAudio(); audio != nil {
						audio.SetPreparing(on)
					}
				},
			})
			if host.lastCall != nil {
				host.network.SetCall(host.lastCall)
			}
		}
		server, err := companion.Start(companion.Config{
			Source:  appSource{shell: companion.ShellSource{Run: hostShell}},
			DataDir: request.DataDir,
			Boot:    boot,
			Install: install,
			Calls:   appCalls{},
			// The root terminal helper, extracted with the app's native libraries.
			PTYHelper: ptyHelper(request.NativeLibraryDir),
			Audio:     host.audio,
			Network:   host.network,
			Policy:    host.policy,
			Addresses: hostAddresses,
		})
		if err != nil {
			return nil, err
		}
		seedCall(server)
		host.server = server
		companion.OnRootGranted = func() {
			selfGrant(context.Background())
			if audio := currentAudio(); audio != nil {
				audio.Recheck()
			}
			if network := currentNetwork(); network != nil {
				network.Recheck()
			}
		}
		go selfGrant(context.Background())
		return &pb.Empty{}, nil
	}

	handlers["host.stop"] = func(context.Context, []byte) (proto.Message, error) {
		host.Lock()
		if host.server != nil {
			host.server.Stop()
			host.server = nil
		}
		audio, network := host.audio, host.network
		host.audio, host.network = nil, nil
		host.Unlock()
		// Outside the lock: the engine may be asking the app (askHost) as it stops.
		if audio != nil {
			audio.Stop()
		}
		if network != nil {
			network.Stop()
		}
		return &pb.Empty{}, nil
	}

	handlers["host.state"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostStateRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if request.RecheckRoot {
			companion.RecheckRoot()
		}
		server := currentServer()
		state := &pb.HostStateResponse{
			Running:       server != nil,
			NeedsRestart:  server == nil || companion.AddressesChanged(server),
			RootSupported: rootSupported,
			RootGranted:   rootSupported && companion.HasRoot(ctx),
		}
		if rootSupported && !state.RootGranted {
			state.RootDetail = companion.RootDetail()
		}
		if audio := currentAudio(); audio != nil {
			state.CallAudio, state.CallAudioDetail = audio.Ready()
		} else if !rootSupported {
			state.CallAudioDetail = "Needs the companion's root build"
		}
		if server != nil {
			state.Addresses = server.Addresses()
		}
		if server != nil {
			for _, s := range server.Sessions() {
				state.Sessions = append(state.Sessions, &pb.HostSession{
					Id: s.ID, Name: s.Name, SignedInMs: s.SignedIn.UnixMilli(), LastUsedMs: s.LastUsed.UnixMilli(),
				})
			}
		}
		return state, nil
	}

	handlers["host.signOut"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostSignOutRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if server := currentServer(); server != nil {
			if request.Id == "" {
				server.SignOutAll()
			} else {
				server.SignOut(request.Id)
			}
		}
		return &pb.Empty{}, nil
	}

	handlers["host.changed"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostChangedRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if server := currentServer(); server != nil {
			switch request.Change {
			case pb.HostChange_HOST_CHANGE_MESSAGES:
				server.MessagesChanged()
			default:
				server.StatusChanged()
			}
		}
		return &pb.Empty{}, nil
	}

	handlers["host.call"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostCallRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if request.Call == nil {
			return &pb.Empty{}, nil
		}
		host.Lock()
		host.lastCall = proto.Clone(request.Call).(*pb.Call)
		server, audio, network := host.server, host.audio, host.network
		host.Unlock()
		if server != nil {
			server.SetCall(request.Call)
		}
		if audio != nil {
			audio.SetCall(request.Call)
		}
		if network != nil {
			network.SetCall(request.Call)
		}
		return &pb.Empty{}, nil
	}

	handlers["host.status"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		return companion.ShellSource{Run: hostShell}.Status(ctx)
	}
}
