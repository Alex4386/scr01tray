//go:build client

package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// MMS through the companion, for clients: attachments over the inline limit go up
// first, and parts come back joined.

const (
	// inlineLimit: attachments whose data together are over this are uploaded first.
	inlineLimit = 512 << 10
	uploadChunk = 256 << 10
	// partLimit is the most one part may be (the companion's limit too).
	partLimit = 8 << 20
)

// uploadLarge uploads attachments with data when their inline total is over 512 KiB,
// and answers the attachments to send (uploaded ones by id).
func uploadLarge(ctx context.Context, client pb.CompanionServiceClient, attachments []*pb.Attachment) ([]*pb.Attachment, error) {
	total := 0
	for _, a := range attachments {
		total += len(a.Data)
	}
	if total <= inlineLimit {
		return attachments, nil
	}
	out := make([]*pb.Attachment, 0, len(attachments))
	for _, a := range attachments {
		if len(a.Data) == 0 {
			out = append(out, a)
			continue
		}
		id, err := upload(ctx, client, a)
		if err != nil {
			return nil, err
		}
		out = append(out, &pb.Attachment{ContentType: a.ContentType, Name: a.Name, UploadId: id})
	}
	return out, nil
}

func upload(ctx context.Context, client pb.CompanionServiceClient, a *pb.Attachment) (string, error) {
	stream, err := client.UploadAttachment(ctx)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(a.Data)
	info := &pb.AttachmentInfo{ContentType: a.ContentType, Name: a.Name, Size: int64(len(a.Data)), Sha256: sum[:]}
	if err := stream.Send(&pb.UploadAttachmentRequest{Part: &pb.UploadAttachmentRequest_Info{Info: info}}); err != nil {
		_, err = stream.CloseAndRecv()
		return "", err
	}
	for offset := 0; offset < len(a.Data); offset += uploadChunk {
		end := min(offset+uploadChunk, len(a.Data))
		if err := stream.Send(&pb.UploadAttachmentRequest{Part: &pb.UploadAttachmentRequest_Data{Data: a.Data[offset:end]}}); err != nil {
			// The server's answer says why.
			_, err = stream.CloseAndRecv()
			return "", err
		}
	}
	reply, err := stream.CloseAndRecv()
	if err != nil {
		return "", err
	}
	return reply.UploadId, nil
}

// messagePart joins GetMessagePart's chunks into one response.
func messagePart(ctx context.Context, client pb.CompanionServiceClient, request *pb.GetMessagePartRequest) (proto.Message, error) {
	stream, err := client.GetMessagePart(ctx, request)
	if err != nil {
		return nil, err
	}
	out := &pb.GetMessagePartResponse{}
	first := true
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if first {
			out.ContentType, out.Name, out.Total = chunk.ContentType, chunk.Name, chunk.Total
			first = false
		}
		if chunk.Offset != int64(len(out.Data)) || len(out.Data)+len(chunk.Data) > partLimit {
			return nil, errors.New("the part arrived out of order or too large")
		}
		out.Data = append(out.Data, chunk.Data...)
	}
	return out, nil
}
