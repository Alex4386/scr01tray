//go:build client

package core

import (
	"encoding/base64"
	"testing"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/push"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

func call(t *testing.T, method string, request proto.Message, response proto.Message) *pb.CallResult {
	t.Helper()
	encoded, _ := proto.Marshal(request)
	result := &pb.CallResult{}
	if err := proto.Unmarshal(Call(method, encoded), result); err != nil {
		t.Fatal(err)
	}
	if response != nil && result.GetError() == "" {
		if err := proto.Unmarshal(result.GetOk(), response); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

// A push sealed as the companion seals it opens through push.open.
func TestPushOpen(t *testing.T) {
	keyReply := &pb.PushSealKeyResponse{}
	if r := call(t, "push.sealKey", &pb.Empty{}, keyReply); r.GetError() != "" || len(keyReply.Key) != 32 {
		t.Fatalf("%v %x", r, keyReply.Key)
	}
	plain, _ := proto.Marshal(&pb.CallPush{CallId: "c1", Number: "01012345678", CallAudio: true})
	sealed, err := push.Seal(keyReply.Key, plain)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{base64.RawURLEncoding.EncodeToString(sealed), base64.URLEncoding.EncodeToString(sealed)} {
		opened := &pb.CallPush{}
		if r := call(t, "push.open", &pb.PushOpenRequest{Key: keyReply.Key, Sealed: text}, opened); r.GetError() != "" ||
			opened.CallId != "c1" || opened.Number != "01012345678" || !opened.CallAudio {
			t.Fatalf("%v %v", r, opened)
		}
	}
	// push.seal (the Debug simulation) and push.open agree.
	sealReply := &pb.PushSealResponse{}
	call(t, "push.seal", &pb.PushSealRequest{Key: keyReply.Key, Call: &pb.CallPush{CallId: "c2"}}, sealReply)
	opened := &pb.CallPush{}
	if r := call(t, "push.open", &pb.PushOpenRequest{Key: keyReply.Key, Sealed: sealReply.Sealed}, opened); r.GetError() != "" || opened.CallId != "c2" {
		t.Fatalf("%v %v", r, opened)
	}

	other, _ := push.NewKey()
	for name, request := range map[string]*pb.PushOpenRequest{
		"other key": {Key: other, Sealed: base64.RawURLEncoding.EncodeToString(sealed)},
		"short key": {Key: other[:5], Sealed: base64.RawURLEncoding.EncodeToString(sealed)},
		"not b64":   {Key: keyReply.Key, Sealed: "!!!"},
		"empty":     {Key: keyReply.Key},
	} {
		if r := call(t, "push.open", request, nil); r.GetError() == "" {
			t.Errorf("%s: opened", name)
		}
	}
}

func TestMessagesMeasureAndRecipient(t *testing.T) {
	measured := &pb.MeasureSmsResponse{}
	call(t, "messages.measure", &pb.MeasureSmsRequest{Body: "안녕"}, measured)
	if measured.Parts != 1 || !measured.Unicode || measured.UnitsLeft != 68 {
		t.Errorf("%v", measured)
	}
	recipient := &pb.NormalizeRecipientResponse{}
	call(t, "messages.normalizeRecipient", &pb.NormalizeRecipientRequest{Text: "010-1234 5678"}, recipient)
	if !recipient.Valid || recipient.Number != "01012345678" || recipient.Key == "" || recipient.Display == "" {
		t.Errorf("%v", recipient)
	}
	call(t, "messages.normalizeRecipient", &pb.NormalizeRecipientRequest{Text: "hello"}, recipient)
	if recipient.Valid || recipient.Error == "" {
		t.Errorf("%v", recipient)
	}
}

func TestErrorKinds(t *testing.T) {
	result := &pb.CallResult{}
	_ = proto.Unmarshal(encodeError(companionclient.ErrNotTrusted), result)
	if result.ErrorKind != pb.ErrorKind_ERROR_KIND_NOT_TRUSTED || result.GetError() == "" {
		t.Errorf("%v", result)
	}
	// A login that needs a pin it lacks fails before any network.
	encoded, _ := proto.Marshal(&pb.CompanionCallRequest{Login: &pb.CompanionLogin{Address: "companion.invalid", RequirePin: true}})
	_ = proto.Unmarshal(Call("companion.capabilities", encoded), result)
	if result.ErrorKind != pb.ErrorKind_ERROR_KIND_NOT_TRUSTED {
		t.Errorf("%v", result)
	}
}
