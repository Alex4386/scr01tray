package mms

import (
	"strconv"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Row status (plan table 1.6), as MessageStore passes an MMS row in SmsMessage:
// mms_pending for m_type 130, raw_status = st (0 when null), mms_status = resp_st for
// sent rows or retr_st for received ones (0 when null).

// Download says where a notification row's download is.
func Download(m *pb.SmsMessage, now time.Time) pb.MmsDownload {
	if !m.MmsPending {
		return pb.MmsDownload_MMS_DOWNLOAD_UNSPECIFIED
	}
	switch {
	case m.RawStatus == StatusDownloading:
		return pb.MmsDownload_MMS_DOWNLOAD_DOWNLOADING
	case m.MmsExpiryMs > 0 && m.MmsExpiryMs < now.UnixMilli():
		return pb.MmsDownload_MMS_DOWNLOAD_EXPIRED
	case m.MmsStatus != 0 && m.MmsStatus != ResponseOK:
		return pb.MmsDownload_MMS_DOWNLOAD_FAILED
	}
	return pb.MmsDownload_MMS_DOWNLOAD_PENDING
}

// Delivery is an MMS row's delivery state.
func Delivery(m *pb.SmsMessage) pb.Delivery {
	switch m.Box {
	case pb.MessageBox_MESSAGE_BOX_INBOX:
		return pb.Delivery_DELIVERY_RECEIVED
	case pb.MessageBox_MESSAGE_BOX_SENT:
		return pb.Delivery_DELIVERY_SENT
	case pb.MessageBox_MESSAGE_BOX_OUTBOX, pb.MessageBox_MESSAGE_BOX_QUEUED:
		switch m.MmsStatus {
		case 0:
			return pb.Delivery_DELIVERY_SENDING
		case ResponseOK:
			return pb.Delivery_DELIVERY_SENT
		}
		return pb.Delivery_DELIVERY_FAILED
	case pb.MessageBox_MESSAGE_BOX_FAILED:
		return pb.Delivery_DELIVERY_FAILED
	}
	if m.MmsPending {
		return pb.Delivery_DELIVERY_RECEIVED
	}
	return pb.Delivery_DELIVERY_UNSPECIFIED
}

// Failed says whether an outgoing row failed (a Retry may send it again).
func Failed(m *pb.SmsMessage) bool {
	return m.Kind == pb.MessageKind_MESSAGE_KIND_MMS && !m.MmsPending && Delivery(m) == pb.Delivery_DELIVERY_FAILED
}

// Decorate fills what Go derives for an MMS row: delivery, download state, the
// participants as people write them, group, the address, the text.
func Decorate(m *pb.SmsMessage, now time.Time) {
	m.Kind = pb.MessageKind_MESSAGE_KIND_MMS
	m.Delivery = Delivery(m)
	m.MmsDownload = Download(m, now)
	if len(m.DisplayAddresses) != len(m.Addresses) {
		m.DisplayAddresses = make([]string, len(m.Addresses))
		for i, a := range m.Addresses {
			m.DisplayAddresses[i] = model.FormatPhoneNumber(a)
		}
	}
	m.Group = len(m.Addresses) > 1
	if m.Address == "" && len(m.Addresses) > 0 {
		m.Address = m.Addresses[0]
	}
	if m.DisplayAddress == "" && m.Address != "" {
		m.DisplayAddress = model.FormatPhoneNumber(m.Address)
	}
	if m.Body == "" {
		var texts []string
		for _, p := range m.Parts {
			if lowerASCII(p.ContentType) == MediaText && p.Text != "" {
				texts = append(texts, p.Text)
			}
		}
		m.Body = strings.Join(texts, "\n")
	}
}

// Snippet is a conversation line for a message without text: "Photo", "2 Photos",
// "Attachment", "2 Attachments".
func Snippet(parts []*pb.MmsPart) string {
	images, others := 0, 0
	for _, p := range parts {
		ct := lowerASCII(p.ContentType)
		switch {
		case ct == MediaText || ct == MediaSMIL:
		case strings.HasPrefix(ct, "image/"):
			images++
		default:
			others++
		}
	}
	switch {
	case images == 1 && others == 0:
		return "Photo"
	case images > 1 && others == 0:
		return strconv.Itoa(images) + " Photos"
	case images+others == 1:
		return "Attachment"
	case images+others > 1:
		return strconv.Itoa(images+others) + " Attachments"
	}
	return ""
}
