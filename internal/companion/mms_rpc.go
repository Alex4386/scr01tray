//go:build companion

package companion

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/Alex4386/scr01tray/internal/mms"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) mms() (*MMS, error) {
	if s.config.MMS == nil {
		return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	return s.config.MMS, nil
}

// uploadScope is the call's upload scope: a hash of its session token.
func uploadScope(ctx context.Context) string {
	token, _ := sessionToken(ctx)
	return sessionKey(token)
}

// GetMessagePart sends a part's bytes in 256 KiB chunks, or its thumbnail.
func (s *Server) GetMessagePart(request *pb.GetMessagePartRequest, stream grpc.ServerStreamingServer[pb.GetMessagePartResponse]) error {
	m, err := s.mms()
	if err != nil {
		return err
	}
	if request.MessageId <= 0 || request.PartId <= 0 {
		return status.Error(codes.InvalidArgument, "no part")
	}
	ctx := stream.Context()
	if request.Thumbnail {
		part, err := m.cfg.Host.MmsPartData(ctx, &pb.HostMmsPartDataRequest{PartId: request.PartId, Thumbnail: true})
		if err != nil {
			return partError(err)
		}
		if part.MessageId != 0 && part.MessageId != request.MessageId {
			return status.Error(codes.NotFound, "The attachment is gone")
		}
		return stream.Send(&pb.GetMessagePartResponse{
			Data: part.Data, Total: int64(len(part.Data)), ContentType: "image/jpeg", Name: part.Name,
		})
	}
	var offset int64
	for {
		chunk, err := m.cfg.Host.MmsPartData(ctx, &pb.HostMmsPartDataRequest{PartId: request.PartId, Offset: offset, Length: partChunk})
		if err != nil {
			return partError(err)
		}
		if offset == 0 {
			if chunk.MessageId != 0 && chunk.MessageId != request.MessageId {
				return status.Error(codes.NotFound, "The attachment is gone")
			}
			if chunk.Total > maxPartBytes {
				return status.Error(codes.FailedPrecondition, "The attachment is over 8 MB")
			}
		}
		reply := &pb.GetMessagePartResponse{Data: chunk.Data, Offset: offset, Total: chunk.Total}
		if offset == 0 {
			reply.ContentType, reply.Name = chunk.ContentType, chunk.Name
		}
		if err := stream.Send(reply); err != nil {
			return err
		}
		offset += int64(len(chunk.Data))
		if len(chunk.Data) == 0 || offset >= chunk.Total || offset > maxPartBytes {
			return nil
		}
	}
}

func partError(err error) error {
	if strings.Contains(strings.ToLower(err.Error()), "not found") {
		return status.Error(codes.NotFound, "The attachment is gone")
	}
	return status.Error(codes.Unavailable, err.Error())
}

// UploadAttachment takes an attachment ahead of SendMessage: info first, then data.
func (s *Server) UploadAttachment(stream grpc.ClientStreamingServer[pb.UploadAttachmentRequest, pb.UploadAttachmentResponse]) error {
	m, err := s.mms()
	if err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	info := first.GetInfo()
	if info == nil {
		return status.Error(codes.InvalidArgument, "Send the attachment's info first")
	}
	ct := strings.ToLower(strings.TrimSpace(info.ContentType))
	if _, ok := mms.AllowedMedia[ct]; !ok {
		return status.Errorf(codes.InvalidArgument, "Can't send %s by MMS", info.ContentType)
	}
	key := uploadScope(stream.Context())
	if err := m.uploads.reserve(key, info.Size); err != nil {
		return status.Error(codes.ResourceExhausted, err.Error())
	}
	var data []byte
	for {
		request, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		chunk := request.GetData()
		if int64(len(data)+len(chunk)) > info.Size {
			return status.Error(codes.InvalidArgument, "More data than the info said")
		}
		data = append(data, chunk...)
	}
	if int64(len(data)) != info.Size {
		return status.Error(codes.InvalidArgument, "Less data than the info said")
	}
	if len(info.Sha256) > 0 {
		sum := sha256.Sum256(data)
		if subtle.ConstantTimeCompare(sum[:], info.Sha256) != 1 {
			return status.Error(codes.DataLoss, "The attachment arrived damaged")
		}
	}
	id, expires, err := m.uploads.add(key, ct, info.Name, data)
	if err != nil {
		if errors.Is(err, errUploadsFull) || errors.Is(err, errUploadTooLarge) {
			return status.Error(codes.ResourceExhausted, err.Error())
		}
		return status.Error(codes.Internal, err.Error())
	}
	return stream.SendAndClose(&pb.UploadAttachmentResponse{UploadId: id, ExpiresMs: expires.UnixMilli()})
}

// DownloadMessage downloads a pending MMS now.
func (s *Server) DownloadMessage(ctx context.Context, request *pb.DownloadMessageRequest) (*pb.DownloadMessageResponse, error) {
	m, err := s.mms()
	if err != nil {
		return nil, err
	}
	if request.Id <= 0 {
		return nil, status.Error(codes.InvalidArgument, "no message")
	}
	message, err := m.DownloadNow(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	return &pb.DownloadMessageResponse{Message: message}, nil
}

// parseKeys reads "sms:<id>" and "mms:<id>".
func parseKeys(keys []string) (sms, mmsIDs []int64, err error) {
	for _, key := range keys {
		kind, id, ok := strings.Cut(key, ":")
		n, convErr := strconv.ParseInt(id, 10, 64)
		if !ok || convErr != nil || n <= 0 {
			return nil, nil, status.Errorf(codes.InvalidArgument, "not a message key")
		}
		switch kind {
		case "sms":
			sms = append(sms, n)
		case "mms":
			mmsIDs = append(mmsIDs, n)
		default:
			return nil, nil, status.Errorf(codes.InvalidArgument, "not a message key")
		}
	}
	return sms, mmsIDs, nil
}

// DeleteMessages deletes messages or a conversation, only as the SMS app.
func (s *Server) DeleteMessages(ctx context.Context, request *pb.DeleteMessagesRequest) (*pb.DeleteMessagesResponse, error) {
	m, err := s.mms()
	if err != nil {
		return nil, err
	}
	messaging, _, err := s.messaging()
	if err != nil {
		return nil, err
	}
	if len(request.Keys) > 500 {
		return nil, status.Error(codes.InvalidArgument, "Too many messages at once")
	}
	smsIDs, mmsIDs, err := parseKeys(request.Keys)
	if err != nil {
		return nil, err
	}
	if len(smsIDs) == 0 && len(mmsIDs) == 0 && request.ThreadId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "no messages")
	}
	if messaging.State(ctx).Mode != pb.MessagingMode_MESSAGING_MODE_COMPANION {
		return nil, status.Error(codes.FailedPrecondition, "Only the SMS app can delete messages")
	}
	var threadSMS, threadMMS []int64
	if request.ThreadId > 0 && s.config.Messages != nil {
		// The thread's rows, so every watcher hears they are gone.
		if rows, err := s.config.Messages.Messages(ctx, &pb.HostMessagesRequest{
			Limit: 500, ThreadId: request.ThreadId, AllBoxes: true, IncludeMms: true,
		}); err == nil {
			for _, r := range rows {
				if r.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
					threadMMS = append(threadMMS, r.Id)
				} else {
					threadSMS = append(threadSMS, r.Id)
				}
			}
		}
	}
	deleted, err := m.cfg.Host.DeleteMessages(ctx, &pb.HostDeleteMessagesRequest{SmsIds: smsIDs, MmsIds: mmsIDs, ThreadId: request.ThreadId})
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	s.messagesChanged(append(smsIDs, threadSMS...), append(mmsIDs, threadMMS...))
	return &pb.DeleteMessagesResponse{Deleted: int32(deleted)}, nil
}
