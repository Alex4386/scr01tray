//go:build companion

package companion

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestInstallUpdate(t *testing.T) {
	var installed []byte
	server, _ := start(t)
	server.config.Install = func(path string) (pb.InstallUpdateResponse_Method, error) {
		installed, _ = os.ReadFile(path)
		return pb.InstallUpdateResponse_METHOD_INSTALLER, nil
	}
	conn := dial(t, server, server.Fingerprint(), adminPassword)

	apk := []byte("not really an apk")
	sum := sha256.Sum256(apk)
	send := func(damaged bool) (*pb.InstallUpdateResponse, error) {
		upload, err := conn.Client.InstallUpdate(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		hash := hex.EncodeToString(sum[:])
		if damaged {
			hash = hex.EncodeToString(make([]byte, 32))
		}
		_ = upload.Send(&pb.InstallUpdateRequest{Part: &pb.InstallUpdateRequest_Info{Info: &pb.UpdateInfo{
			Version: "9.9.9", Size: int64(len(apk)), Sha256: hash,
		}}})
		_ = upload.Send(&pb.InstallUpdateRequest{Part: &pb.InstallUpdateRequest_Chunk{Chunk: apk[:5]}})
		_ = upload.Send(&pb.InstallUpdateRequest{Part: &pb.InstallUpdateRequest_Chunk{Chunk: apk[5:]}})
		return upload.CloseAndRecv()
	}

	reply, err := send(false)
	if err != nil || reply.Method != pb.InstallUpdateResponse_METHOD_INSTALLER || string(installed) != string(apk) {
		t.Fatalf("%v %v %q", reply, err, installed)
	}
	if _, err := send(true); status.Code(err) != codes.DataLoss {
		t.Fatalf("damaged update: want DataLoss, got %v", err)
	}
}
