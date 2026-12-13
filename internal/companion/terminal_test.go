//go:build companion && terminal

package companion

import (
	"strings"
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

func TestTerminal(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), adminPassword)

	stream, err := conn.Client.OpenTerminal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	send := func(request *pb.OpenTerminalRequest) {
		if err := stream.Send(request); err != nil {
			t.Fatal(err)
		}
	}
	send(&pb.OpenTerminalRequest{Input: &pb.OpenTerminalRequest_Resize{Resize: &pb.TerminalSize{Rows: 30, Columns: 100}}})
	send(&pb.OpenTerminalRequest{Input: &pb.OpenTerminalRequest_Data{Data: []byte("stty size; exit 3\n")}})

	var output strings.Builder
	for {
		reply, err := stream.Recv()
		if err != nil {
			t.Fatalf("%v; output %q", err, output.String())
		}
		if data := reply.GetData(); data != nil {
			output.Write(data)
			continue
		}
		if code := reply.GetExitCode(); code != 3 {
			t.Errorf("exit %d", code)
		}
		break
	}
	if !strings.Contains(output.String(), "30 100") {
		t.Errorf("output %q", output.String())
	}
}
