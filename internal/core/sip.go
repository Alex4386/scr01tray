//go:build companion

package core

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"

	"github.com/Alex4386/scr01tray/internal/android"
	"github.com/Alex4386/scr01tray/internal/companion"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// The SIP service's ties to the app: the current server for calls, the app's codecs.

var errNoServer = errors.New("the companion is not running")

// sipBackend reaches the current server at each use: a server restart (hotspot
// change) does not touch SIP.
type sipBackend struct{}

func (sipBackend) Place(ctx context.Context, number string) error {
	server := currentServer()
	if server == nil {
		return errNoServer
	}
	_, err := server.Place(ctx, number)
	return err
}

func (sipBackend) Answer(ctx context.Context) error {
	server := currentServer()
	if server == nil {
		return errNoServer
	}
	return server.Answer(ctx)
}

func (sipBackend) End(ctx context.Context) error {
	server := currentServer()
	if server == nil {
		return errNoServer
	}
	return server.End(ctx)
}

func (sipBackend) Precise(ctx context.Context) (android.PreciseCall, error) {
	// DUMP is granted to the app: no root needed, and none is asked for.
	out, err := companion.LocalShell(ctx, android.PreciseCallCommand)
	if err != nil && strings.TrimSpace(out) == "" {
		return android.PreciseCall{}, err
	}
	return android.ParsePreciseCallState(out), nil
}

// sipAudio is the call audio engine of the moment.
type sipAudio struct{}

func (sipAudio) Carries() bool {
	audio := currentAudio()
	return audio != nil && audio.Carries()
}

func (sipAudio) AttachSIP(ctx context.Context) (companion.SIPLeg, error) {
	audio := currentAudio()
	if audio == nil {
		return nil, errors.New("no call audio")
	}
	return audio.AttachSIP(ctx)
}

// codecList is what HOST_OP_CODEC_LIST said, asked once.
var codecList struct {
	sync.Once
	kinds map[pb.HostCodecOpenRequest_Kind]bool
}

func hostCodecKinds() map[pb.HostCodecOpenRequest_Kind]bool {
	codecList.Do(func() {
		codecList.kinds = map[pb.HostCodecOpenRequest_Kind]bool{}
		response := &pb.HostCodecListResponse{}
		if err := askHost(pb.HostOp_HOST_OP_CODEC_LIST, &pb.Empty{}, response); err != nil {
			log.Printf("sip: codec list: %v", err)
			return
		}
		for _, k := range response.Kinds {
			codecList.kinds[k] = true
		}
		log.Printf("sip: app codecs: %s", strings.Join(response.Names, ", "))
	})
	return codecList.kinds
}

func hostOpus() bool {
	kinds := hostCodecKinds()
	return kinds[pb.HostCodecOpenRequest_KIND_OPUS_DECODER] && kinds[pb.HostCodecOpenRequest_KIND_OPUS_ENCODER]
}

// openSIPCodec opens an app MediaCodec for the SIP bridge.
func openSIPCodec(kind voice.CodecKind, bitRate int) (voice.Codec, int, error) {
	request := &pb.HostCodecOpenRequest{BitRate: int32(bitRate)}
	switch kind {
	case voice.KindAMRWBDecoder:
		request.Kind = pb.HostCodecOpenRequest_KIND_AMR_WB_DECODER
	case voice.KindAMRWBEncoder:
		request.Kind = pb.HostCodecOpenRequest_KIND_AMR_WB_ENCODER
	case voice.KindOpusDecoder:
		request.Kind, request.SampleRate, request.Channels = pb.HostCodecOpenRequest_KIND_OPUS_DECODER, 16000, 1
		request.Csd0 = voice.OpusHead(0, 16000)
		request.CodecDelayNs, request.SeekPrerollNs = voice.OpusPreSkipNs(0), voice.OpusSeekPreRollNs
	case voice.KindOpusEncoder:
		request.Kind, request.SampleRate, request.Channels = pb.HostCodecOpenRequest_KIND_OPUS_ENCODER, 16000, 1
	default:
		return nil, 0, errors.New("unknown codec")
	}
	response := &pb.HostCodecOpenResponse{}
	if err := askHost(pb.HostOp_HOST_OP_CODEC_OPEN, request, response); err != nil {
		return nil, 0, err
	}
	rate := int(response.OutputSampleRate)
	if rate == 0 {
		rate = 16000
	}
	return hostCodec{id: response.Id}, rate, nil
}

func currentSIP() *companion.SIP {
	host.Lock()
	defer host.Unlock()
	return host.sip
}

func init() {
	handlers["host.sip"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		service := currentSIP()
		if service == nil {
			return &pb.SipState{Detail: "Needs the companion's root build"}, nil
		}
		return service.State(ctx), nil
	}
	handlers["host.setSip"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.SipSettings{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		service := currentSIP()
		if service == nil {
			return nil, errors.New("SIP needs the companion's root build")
		}
		return service.Set(ctx, request)
	}
	handlers["host.removeSipRegistration"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.RemoveSipRegistrationRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		if service := currentSIP(); service != nil {
			service.RemoveRegistration(request.Id)
		}
		return &pb.Empty{}, nil
	}
}
