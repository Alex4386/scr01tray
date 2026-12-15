//go:build companion

package companion

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxUpdate bounds an APK upload.
const maxUpdate = 128 << 20

// UpdateFile is where a received APK waits to be installed.
func UpdateFile(dataDir string) string { return filepath.Join(dataDir, "update.apk") }

// InstallUpdate receives an APK, checks its size and hash, and hands it to the
// installer. Android itself refuses an APK not signed like the installed one.
func (s *Server) InstallUpdate(stream grpc.ClientStreamingServer[pb.InstallUpdateRequest, pb.InstallUpdateResponse]) error {
	if s.config.Install == nil {
		return status.Error(codes.Unimplemented, "this companion cannot update itself")
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	info := first.GetInfo()
	if info == nil || info.GetSize() <= 0 || info.GetSize() > maxUpdate {
		return status.Error(codes.InvalidArgument, "send the update's size and hash first")
	}

	path := UpdateFile(s.config.DataDir)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return status.Errorf(codes.Internal, "%v", err)
	}
	hash := sha256.New()
	written, err := receive(stream, io.MultiWriter(file, hash), info.GetSize())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	if written != info.GetSize() || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), info.GetSha256()) {
		_ = os.Remove(path)
		return status.Error(codes.DataLoss, "the update arrived damaged")
	}

	// Android refuses an update signed with another key, and with su the install runs
	// after this answers: say so now, not by never coming back updated.
	if same, err := sameSigner(path); err != nil || !same {
		_ = os.Remove(path)
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "the update isn't a signed APK: %v", err)
		}
		return status.Error(codes.FailedPrecondition, "this update is signed with a different key than the installed companion "+
			"(a development build): uninstall the companion on the SCR01 first, then install this one")
	}

	method, err := s.config.Install(path)
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "install: %v", err)
	}
	return stream.SendAndClose(&pb.InstallUpdateResponse{Method: method})
}

func receive(stream grpc.ClientStreamingServer[pb.InstallUpdateRequest, pb.InstallUpdateResponse], w io.Writer, size int64) (int64, error) {
	var written int64
	for {
		part, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return written, nil
		}
		if err != nil {
			return written, err
		}
		chunk := part.GetChunk()
		if written+int64(len(chunk)) > size {
			return written, status.Error(codes.InvalidArgument, "more than the size sent")
		}
		n, err := w.Write(chunk)
		written += int64(n)
		if err != nil {
			return written, status.Errorf(codes.Internal, "%v", err)
		}
	}
}
