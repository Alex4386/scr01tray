//go:build companion

package core

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/companion"
	"github.com/Alex4386/scr01tray/internal/mms"
	"github.com/Alex4386/scr01tray/internal/netmode"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/status"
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
	// limiter counts failed sign-ins per source, made at the first start: a server
	// restart (hotspot change, the remote switch) keeps the counts.
	limiter *companion.Limiter
	// messaging is the SMS side (Enable SMS and the device steps), made at the first
	// start.
	messaging *companion.Messaging
	// push rings clients' iPhones, made at the first start; nil when its key could
	// not be made.
	push *companion.PushSender
	// mms receives and sends MMS, made at the first start.
	mms *companion.MMS
	// sip is the SIP service, made with audio (root build).
	sip *companion.SIP
}

// appMessages is the SCR01's SMS through the app (the SMS role's side).
type appMessages struct{}

func (appMessages) State(context.Context) (*pb.HostMessagingStateResponse, error) {
	response := &pb.HostMessagingStateResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MESSAGING_STATE, &pb.Empty{}, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) Messages(_ context.Context, request *pb.HostMessagesRequest) ([]*pb.SmsMessage, error) {
	response := &pb.HostMessagesResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MESSAGES, request, response); err != nil {
		return nil, err
	}
	return response.Messages, nil
}

func (appMessages) Conversations(_ context.Context, request *pb.HostConversationsRequest) ([]*pb.Conversation, error) {
	response := &pb.HostConversationsResponse{}
	if err := askHost(pb.HostOp_HOST_OP_CONVERSATIONS, request, response); err != nil {
		return nil, err
	}
	return response.Conversations, nil
}

func (appMessages) SendSMS(_ context.Context, address, body string) (*pb.HostSendSmsResponse, error) {
	response := &pb.HostSendSmsResponse{}
	if err := askHost(pb.HostOp_HOST_OP_SEND_SMS, &pb.HostSendSmsRequest{Address: address, Body: body}, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) MarkRead(_ context.Context, threadID int64, ids []int64) (int, error) {
	response := &pb.MarkReadResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MARK_READ, &pb.MarkReadRequest{ThreadId: threadID, Ids: ids}, response); err != nil {
		return 0, err
	}
	return int(response.Updated), nil
}

// The MMS side (companion.MMSHost).

func (appMessages) MmsConfig(context.Context) (*pb.HostMmsConfigResponse, error) {
	response := &pb.HostMmsConfigResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MMS_CONFIG, &pb.Empty{}, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) MmsStore(_ context.Context, request *pb.HostMmsStoreRequest) (*pb.HostMmsStoreResponse, error) {
	response := &pb.HostMmsStoreResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MMS_STORE, request, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) MmsSend(_ context.Context, request *pb.HostMmsSendRequest) error {
	return askHost(pb.HostOp_HOST_OP_MMS_SEND, request, &pb.Empty{})
}

func (appMessages) MmsDownload(_ context.Context, request *pb.HostMmsDownloadRequest) error {
	return askHost(pb.HostOp_HOST_OP_MMS_DOWNLOAD, request, &pb.Empty{})
}

func (appMessages) MmsUpdate(_ context.Context, request *pb.HostMmsUpdateRequest) error {
	return askHost(pb.HostOp_HOST_OP_MMS_UPDATE, request, &pb.Empty{})
}

func (appMessages) MmsPartData(_ context.Context, request *pb.HostMmsPartDataRequest) (*pb.HostMmsPartDataResponse, error) {
	response := &pb.HostMmsPartDataResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MMS_PART_DATA, request, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) MmsFind(_ context.Context, request *pb.HostMmsFindRequest) (*pb.HostMmsFindResponse, error) {
	response := &pb.HostMmsFindResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MMS_FIND, request, response); err != nil {
		return nil, err
	}
	return response, nil
}

func (appMessages) MarkReadMMS(_ context.Context, ids []int64) (int, error) {
	response := &pb.MarkReadResponse{}
	if err := askHost(pb.HostOp_HOST_OP_MARK_READ, &pb.MarkReadRequest{MmsIds: ids}, response); err != nil {
		return 0, err
	}
	return int(response.Updated), nil
}

func (appMessages) DeleteMessages(_ context.Context, request *pb.HostDeleteMessagesRequest) (int, error) {
	response := &pb.DeleteMessagesResponse{}
	if err := askHost(pb.HostOp_HOST_OP_DELETE_MESSAGES, request, response); err != nil {
		return 0, err
	}
	return int(response.Deleted), nil
}

func (appMessages) ThreadID(_ context.Context, addresses []string) (int64, error) {
	response := &pb.HostThreadIdResponse{}
	if err := askHost(pb.HostOp_HOST_OP_THREAD_ID, &pb.HostThreadIdRequest{Addresses: addresses}, response); err != nil {
		return 0, err
	}
	return response.ThreadId, nil
}

func currentMMS() *companion.MMS {
	host.Lock()
	defer host.Unlock()
	return host.mms
}

func roleRefresh(context.Context) error {
	return askHost(pb.HostOp_HOST_OP_SMS_ROLE_REFRESH, &pb.Empty{}, &pb.HostRoleRefreshResponse{})
}

func currentMessaging() *companion.Messaging {
	host.Lock()
	defer host.Unlock()
	return host.messaging
}

func currentPush() *companion.PushSender {
	host.Lock()
	defer host.Unlock()
	return host.push
}

// ringing says whether the call the app last reported rings with that id: push
// retries stop when not.
func ringing(id string) bool {
	host.Lock()
	defer host.Unlock()
	return host.lastCall.GetState() == pb.Call_STATE_RINGING && host.lastCall.GetId() == id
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
// serving, and its port accepted on its own Wi‑Fi addresses (every interface with
// "Allow remote connections"), ahead of the SCR01's firewall, which drops what it
// does not know. Each step is idempotent: this runs at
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
		commands = append(commands, companion.FirewallCommands(server.Addresses(), server.Remote())...)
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

// currentVoice is what VoLTE Calls and Re-register need.
// plainError is a gRPC status error's message alone, for the companion's own screen:
// it shows err.Error() as it is.
func plainError(err error) error {
	if err == nil {
		return nil
	}
	if st, ok := status.FromError(err); ok {
		return errors.New(st.Message())
	}
	return err
}

func currentVoice() (*companion.PolicyStore, *companion.CallAudio, *companion.Network) {
	host.Lock()
	defer host.Unlock()
	return host.policy, host.audio, host.network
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
		if host.messaging == nil {
			store := companion.NewMessagingStore(request.DataDir)
			config := companion.MessagingConfig{
				Store: store, Host: appMessages{}, Package: companionPackage, RoleRefresh: roleRefresh,
				// Enable SMS needs the root build as well as su.
				Root: func(ctx context.Context) bool { return rootSupported && companion.HasRoot(ctx) },
			}
			if rootSupported {
				// The device steps behind Enable SMS need the root build.
				config.Shell = hostShell
			}
			host.messaging = companion.NewMessaging(config)
			store.Subscribe(func() {
				if audio := currentAudio(); audio != nil {
					audio.Recheck()
				}
				if server := currentServer(); server != nil {
					server.MessagingStateChanged()
				}
			})
		}
		if host.mms == nil {
			host.mms = companion.NewMMS(companion.MMSConfig{
				Host: appMessages{}, Messages: appMessages{}, Messaging: host.messaging, DataDir: request.DataDir,
				Changed: func(sms, mms []int64) {
					if server := currentServer(); server != nil {
						server.MMSChanged(sms, mms)
					}
				},
			})
			host.mms.Start()
		}
		if host.push == nil {
			push, err := companion.NewPushSender(request.DataDir)
			if err != nil {
				log.Printf("call push: %v", err)
			} else {
				push.SetRinging(ringing)
				// Clients in the foreground with a live calls stream see the call
				// there: no push. Called outside the sender's lock and host's.
				push.SetForeground(func(clientID string) bool {
					server := currentServer()
					return server != nil && server.InForeground(clientID)
				})
				host.push = push
			}
		}
		if host.policy == nil {
			host.policy = companion.NewPolicyStore(request.DataDir)
			// VoLTE Calls turned on runs the voice setup at once.
			host.policy.Subscribe(func() {
				if audio := currentAudio(); audio != nil {
					audio.PolicyChanged()
				}
			})
		}
		if rootSupported && host.audio == nil {
			messaging, policy := host.messaging, host.policy
			host.audio = companion.NewCallAudio(companion.AudioConfig{
				Codecs:        hostCodecs{},
				Helper:        ptyHelper(request.NativeLibraryDir),
				OverlayAPK:    filepath.Join(request.DataDir, "voice-cinnamon.apk"),
				SMSOverlayAPK: filepath.Join(request.DataDir, "voice-sms-cinnamon.apk"),
				WantSMS:       messaging.WantSMS,
				AfterSetup:    messaging.AfterSetup,
				Shell:         hostShell,
				Root:          companion.HasRoot,
				VoLTESetup:    func() bool { return netmode.VoLTESetup(policy.Get()) },
			})
			messaging.SetRecheck(host.audio.Recheck)
			if host.lastCall != nil {
				host.audio.SetCall(host.lastCall)
			}
		}
		if rootSupported && host.sip == nil {
			host.sip = companion.NewSIP(companion.SIPConfig{
				DataDir: request.DataDir, Backend: sipBackend{}, Audio: sipAudio{}, Shell: hostShell,
				Open: openSIPCodec, Opus: hostOpus, RootBuild: true,
				Changed: func() {
					if server := currentServer(); server != nil {
						server.StatusChanged()
					}
				},
			})
			if host.lastCall != nil {
				host.sip.SetCall(host.lastCall)
			}
		}
		if host.limiter == nil {
			host.limiter = companion.NewLimiter()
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
			Remote:    request.AllowRemote,
			Limiter:   host.limiter,
			Messages:  appMessages{},
			Messaging: host.messaging,
			Push:      host.push,
			MMS:       host.mms,
			SIP:       host.sip,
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
		audio, network, messaging, sipService := host.audio, host.network, host.messaging, host.sip
		host.audio, host.network, host.sip = nil, nil, nil
		host.Unlock()
		// SIP first: it ends a SIP call (and the VoLTE call under it) while the engine
		// still runs.
		if sipService != nil {
			sipService.Stop()
		}
		if messaging != nil {
			// A pass of a new engine runs the SMS steps again.
			messaging.SetRecheck(nil)
		}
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
			state.CallAudioDetail = companion.NoCallAudioDetail()
		}
		if server != nil {
			if push := currentPush(); push != nil {
				for _, t := range push.Targets() {
					state.PushTargets = append(state.PushTargets, &pb.HostPushTarget{
						ClientId: t.ClientId, Name: t.ClientName, RegisteredMs: t.RegisteredMs,
						ExpiresMs: t.ExpiresMs, LastSentMs: t.LastSentMs, LastResult: t.LastResult, Sandbox: t.Sandbox,
					})
				}
			}
			state.Addresses = companion.ShownAddresses(server)
			state.Remote = server.Remote()
			state.Fingerprint = server.Fingerprint()
			for _, s := range server.Sessions() {
				state.Sessions = append(state.Sessions, &pb.HostSession{
					Id: s.ID, Name: s.Name, SignedInMs: s.SignedIn.UnixMilli(), LastUsedMs: s.LastUsed.UnixMilli(),
					Remote: s.Remote,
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
				// Signed-out iPhones must not ring either.
				if push := currentPush(); push != nil {
					push.RemoveAll()
				}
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
				if request.MessageId != 0 {
					server.MessagesChanged(request.MessageId)
				} else {
					server.MessagesChanged()
				}
			case pb.HostChange_HOST_CHANGE_MESSAGING_STATE:
				server.MessagingStateChanged()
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
		previous := host.lastCall.GetState()
		// One id from ringing to the end: the push and CallKit match calls by it.
		companion.StampCallID(host.lastCall, request.Call)
		host.lastCall = proto.Clone(request.Call).(*pb.Call)
		server, audio, network, push, sipService := host.server, host.audio, host.network, host.push, host.sip
		host.Unlock()
		if server != nil {
			// An outgoing call that prepared keeps the id it had while PREPARING
			// (the server's): store that one, so later reports and seedCall carry it.
			if id := server.SetCall(request.Call); id != "" && id != request.Call.Id {
				host.Lock()
				if host.lastCall.GetId() == request.Call.Id {
					host.lastCall.Id = id
				}
				host.Unlock()
				request.Call.Id = id
			}
		}
		if audio != nil {
			audio.SetCall(request.Call)
		}
		if network != nil {
			network.SetCall(request.Call)
		}
		if sipService != nil {
			// Only queues: host.call runs on Android's main thread.
			sipService.SetCall(request.Call)
		}
		if push != nil {
			push.CallChanged(request.Call, previous, audio != nil && audio.Carries())
		}
		return &pb.Empty{}, nil
	}

	handlers["host.messaging"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		messaging := currentMessaging()
		if messaging == nil {
			return nil, errors.New("the companion has not started")
		}
		return messaging.State(ctx), nil
	}

	handlers["host.setMessaging"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.MessagingSettings{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		messaging := currentMessaging()
		if messaging == nil {
			return nil, errors.New("the companion has not started")
		}
		return messaging.Set(ctx, request)
	}

	handlers["host.mmsNotification"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostMmsPushRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return mms.DecodeNotificationInd(request.Pdu)
	}

	// The WAP push of an MMS: the notification row, and the download when automatic.
	handlers["host.mmsReceived"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostMmsPushRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		service := currentMMS()
		if service == nil {
			return nil, errors.New("the companion has not started")
		}
		return service.Received(ctx, request)
	}

	// What MmsService answered for a send or a download.
	handlers["host.mmsResult"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostMmsResultRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		service := currentMMS()
		if service == nil {
			return nil, errors.New("the companion has not started")
		}
		if err := service.Result(ctx, request); err != nil {
			return nil, err
		}
		return &pb.Empty{}, nil
	}

	handlers["host.removePushTarget"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.HostRemovePushTargetRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if push := currentPush(); push != nil {
			push.Unregister(request.ClientId)
		}
		return &pb.Empty{}, nil
	}

	// VoLTE Calls and IMS (Re-register), for the companion's screen.
	handlers["host.voice"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		policy, audio, network := currentVoice()
		if policy == nil {
			return nil, errors.New("the companion has not started")
		}
		return companion.VoiceState(ctx, audio, network, policy), nil
	}
	handlers["host.setCallPolicy"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.CallPolicy{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		policy, audio, network := currentVoice()
		if policy == nil {
			return nil, errors.New("the companion has not started")
		}
		if _, err := policy.Set(request); err != nil {
			return nil, plainError(err)
		}
		return companion.VoiceState(ctx, audio, network, policy), nil
	}
	handlers["host.reregisterIms"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.ReregisterImsRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		policy, audio, network := currentVoice()
		response, err := companion.ReregisterIMS(ctx, audio, network, policy, request.RestartPhone)
		return response, plainError(err)
	}

	handlers["host.status"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		return companion.ShellSource{Run: hostShell}.Status(ctx)
	}
}
