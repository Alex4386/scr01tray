package mms

import (
	"fmt"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// LG U+'s limits (Samsung Korea's support page and AOSP carrier config 1892): what
// the state carries when Android's carrier config says nothing.
const (
	DefaultMaxMessageBytes = 1 << 20
	DefaultMaxImageWidth   = 1280
	DefaultMaxImageHeight  = 960
	DefaultMaxAttachments  = 5
	DefaultMaxTextBytes    = 2000
)

// Limits are the carrier's MMS limits.
type Limits struct {
	MaxMessageBytes int64
	MaxImageWidth   int
	MaxImageHeight  int
	MaxAttachments  int
	MaxTextBytes    int
}

// LimitsFrom reads MmsState's limits, LG U+'s where it has none.
func LimitsFrom(state *pb.MmsState) Limits {
	l := Limits{
		MaxMessageBytes: state.GetMaxMessageBytes(), MaxImageWidth: int(state.GetMaxImageWidth()),
		MaxImageHeight: int(state.GetMaxImageHeight()), MaxAttachments: int(state.GetMaxAttachments()),
		MaxTextBytes: int(state.GetMaxTextBytes()),
	}
	if l.MaxMessageBytes <= 0 {
		l.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if l.MaxImageWidth <= 0 {
		l.MaxImageWidth = DefaultMaxImageWidth
	}
	if l.MaxImageHeight <= 0 {
		l.MaxImageHeight = DefaultMaxImageHeight
	}
	if l.MaxAttachments <= 0 {
		l.MaxAttachments = DefaultMaxAttachments
	}
	if l.MaxTextBytes <= 0 {
		l.MaxTextBytes = DefaultMaxTextBytes
	}
	return l
}

// LimitsFromConfig: the carrier config's size (when it gives one), images no larger
// than LG U+'s 1280x960 nor the carrier config's, 5 attachments, 2,000 text bytes.
func LimitsFromConfig(config *pb.HostMmsConfigResponse) Limits {
	l := Limits{
		MaxMessageBytes: config.GetMaxMessageSize(), MaxImageWidth: DefaultMaxImageWidth,
		MaxImageHeight: DefaultMaxImageHeight, MaxAttachments: DefaultMaxAttachments,
		MaxTextBytes: DefaultMaxTextBytes,
	}
	if l.MaxMessageBytes <= 0 {
		l.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if w := int(config.GetMaxImageWidth()); w > 0 && w < l.MaxImageWidth {
		l.MaxImageWidth = w
	}
	if h := int(config.GetMaxImageHeight()); h > 0 && h < l.MaxImageHeight {
		l.MaxImageHeight = h
	}
	return l
}

// Fill puts the limits into a state.
func (l Limits) Fill(state *pb.MmsState) {
	state.MaxMessageBytes = l.MaxMessageBytes
	state.MaxImageWidth = int32(l.MaxImageWidth)
	state.MaxImageHeight = int32(l.MaxImageHeight)
	state.MaxAttachments = int32(l.MaxAttachments)
	state.MaxTextBytes = int32(l.MaxTextBytes)
}

// TextBytes counts text as Korean phones do for the carrier's text limit: one byte
// for ASCII, two for anything else (EUC-KR).
func TextBytes(text string) int {
	n := 0
	for _, r := range text {
		if r < 0x80 {
			n++
		} else {
			n += 2
		}
	}
	return n
}

// Overhead is how many bytes an m-send-req takes beyond its text and attachment data,
// at most, for this many recipients, attachments of these types, and a subject: the
// PDU composed with empty data, plus room for lengths and names to grow.
func Overhead(recipients int, subject string, attachments []Attachment, text string) int64 {
	to := make([]string, max(recipients, 1))
	for i := range to {
		to[i] = "+821000000000"
	}
	empty := make([]Attachment, len(attachments))
	for i, a := range attachments {
		empty[i] = Attachment{ContentType: a.ContentType, Name: a.Name}
	}
	if text == "" {
		text = " "
	}
	req := &SendReq{TransactionID: NewTransactionID(), Date: time.Now(), To: to, Subject: subject, Text: text, Attachments: empty}
	pdu, err := ComposeSendReq(req)
	if err != nil {
		return 0
	}
	// Each data length may take up to 4 more uintvar octets once filled, and a real
	// name (up to 60 bytes, in the name, Content-ID, Content-Location and SMIL) more
	// than the placeholder's.
	return int64(len(pdu)-len(text)) + int64(4*(len(attachments)+2)) + int64(240*len(attachments))
}

// Budget answers MmsBudgetRequest: what each new image may take.
func Budget(request *pb.MmsBudgetRequest) *pb.MmsBudgetResponse {
	l := LimitsFrom(request.GetLimits())
	response := &pb.MmsBudgetResponse{}
	count := len(request.AttachmentSizes) + int(request.NewImages)
	response.AttachmentsLeft = int32(max(l.MaxAttachments-len(request.AttachmentSizes), 0))
	placeholders := make([]Attachment, count)
	for i := range placeholders {
		placeholders[i] = Attachment{ContentType: MediaJPEG}
	}
	used := Overhead(int(max(request.Recipients, 1)), request.Subject, placeholders, request.Body) + int64(len(request.Body))
	for _, size := range request.AttachmentSizes {
		used += max(size, 0)
	}
	left := l.MaxMessageBytes - used
	switch {
	case int(request.Recipients) > MaxRecipients:
		response.Error = fmt.Sprintf("Up to %d recipients", MaxRecipients)
	case TextBytes(request.Body) > l.MaxTextBytes:
		response.Error = fmt.Sprintf("The text is too long for MMS (%d of %d bytes)", TextBytes(request.Body), l.MaxTextBytes)
	case count > l.MaxAttachments:
		response.Error = fmt.Sprintf("Up to %d attachments", l.MaxAttachments)
	case left < 0:
		response.Error = TooLarge(used, l.MaxMessageBytes)
	case request.NewImages > 0 && left/int64(request.NewImages) <= 0:
		// No room for the new images: BytesPerNewImage 0 would read as no limit.
		response.Error = TooLarge(used+int64(request.NewImages), l.MaxMessageBytes)
	}
	if request.NewImages > 0 && left > 0 && count <= l.MaxAttachments {
		response.BytesPerNewImage = left / int64(request.NewImages)
	}
	if request.NewImages == 0 {
		response.Fits = response.Error == ""
	} else {
		// Fits: the message as it is, without the images about to be added.
		recipients := int(max(request.Recipients, 1))
		without := used - Overhead(recipients, request.Subject, placeholders, request.Body) +
			Overhead(recipients, request.Subject, placeholders[:len(request.AttachmentSizes)], request.Body)
		response.Fits = without <= l.MaxMessageBytes && int(request.Recipients) <= MaxRecipients &&
			TextBytes(request.Body) <= l.MaxTextBytes && len(request.AttachmentSizes) <= l.MaxAttachments
	}
	return response
}

// TooLarge is the error for a PDU over the limit.
func TooLarge(size, limit int64) string {
	return fmt.Sprintf("Too large for MMS (%d KB of %d KB)", (size+1023)/1024, limit/1024)
}

// ChooseKind says whether a message goes as SMS or MMS: MMS for attachments, a
// subject or several recipients, and for text longer than 10 SMS parts when MMS is
// available.
func ChooseKind(request *pb.ChooseKindRequest) *pb.ChooseKindResponse {
	recipients, attachments := int(request.Recipients), int(request.Attachments)
	subject := strings.TrimSpace(request.Subject)
	switch {
	case recipients <= 0:
		return &pb.ChooseKindResponse{Error: "Add a recipient"}
	case recipients > MaxRecipients:
		return &pb.ChooseKindResponse{Error: fmt.Sprintf("Up to %d recipients", MaxRecipients)}
	case strings.TrimSpace(request.Body) == "" && attachments == 0:
		return &pb.ChooseKindResponse{Error: "Write a message"}
	}
	mms := &pb.ChooseKindResponse{Kind: pb.MessageKind_MESSAGE_KIND_MMS}
	if attachments > 0 || recipients > 1 || subject != "" {
		if !request.MmsAvailable {
			return &pb.ChooseKindResponse{Kind: pb.MessageKind_MESSAGE_KIND_MMS, Error: "MMS isn't available on the SCR01"}
		}
		return mms
	}
	if model.MeasureSMS(request.Body, request.Format).TooLong {
		if request.MmsAvailable {
			return mms
		}
		return &pb.ChooseKindResponse{Kind: pb.MessageKind_MESSAGE_KIND_SMS, Error: fmt.Sprintf("The message is longer than %d texts", model.MaxSMSParts)}
	}
	return &pb.ChooseKindResponse{Kind: pb.MessageKind_MESSAGE_KIND_SMS}
}
