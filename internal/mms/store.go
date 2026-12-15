package mms

import (
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Participants are everyone in a message but us: the sender, To and Cc, without our
// own numbers, each once (by model.AddressKey). Without our numbers and with a single
// To, that To is us: the sender alone.
func Participants(from string, to, cc, own []string) []string {
	ownKeys := map[string]bool{}
	for _, n := range own {
		if k := model.AddressKey(n); k != "" {
			ownKeys[k] = true
		}
	}
	candidates := []string{from}
	if len(ownKeys) == 0 && len(to) == 1 && len(cc) == 0 {
		// The one To is this SCR01.
	} else {
		candidates = append(candidates, to...)
		candidates = append(candidates, cc...)
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range candidates {
		a = DecodeAddress(a)
		if a == "" || strings.EqualFold(a, InsertAddressToken) {
			continue
		}
		k := model.AddressKey(a)
		if ownKeys[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, a)
	}
	return out
}

// rowVersion is MMS 1.2 as Telephony's v column keeps it (AOSP PduHeaders' value).
const rowVersion = 0x12

// partRows turns parts into part rows: text and SMIL as text (UTF-8), the rest as data.
func partRows(parts []Part) []*pb.HostMmsPartRow {
	rows := make([]*pb.HostMmsPartRow, 0, len(parts))
	for i, p := range parts {
		row := &pb.HostMmsPartRow{
			Seq: int32(i), ContentType: lowerASCII(p.ContentType), Name: p.DisplayName(),
			ContentId: p.ContentID, ContentLocation: p.ContentLocation,
		}
		if p.IsText() || p.IsSMIL() {
			row.Text = p.Text()
			row.Charset = charsetUTF8
		} else {
			row.Data = p.Data
			row.Charset = int32(p.Charset)
		}
		rows = append(rows, row)
	}
	return rows
}

// InboxPlan is the inbox row for a downloaded m-retrieve-conf. replaceID is the
// notification row it replaces.
func InboxPlan(m *Message, size int, own []string, subID int32, contentLocation string, replaceID int64, now time.Time) *pb.HostMmsStoreRequest {
	date := m.Date
	if date <= 0 || date > now.Unix()+24*3600 {
		date = now.Unix()
	}
	from := m.From
	if from == "" {
		from = InsertAddressToken
	}
	plan := &pb.HostMmsStoreRequest{
		Box: BoxInbox, MessageType: TypeRetrieveConf, DateS: now.Unix(), DateSentS: date,
		MessageId: m.MessageID, TransactionId: m.TransactionID, ContentLocation: contentLocation,
		ContentType: m.ContentType.Media, Size: int64(size), SubId: subID,
		Parts: partRows(m.Parts), ThreadAddresses: Participants(m.From, m.To, m.Cc, own),
		ReplaceId: replaceID, Priority: int32(m.Priority), MessageClass: int32(m.MessageClass),
		Version: int32(m.Version), RetrieveStatus: int32(m.RetrieveStatus),
	}
	if m.Version == 0 {
		plan.Version = rowVersion
	}
	if m.Subject != "" {
		plan.Subject, plan.SubjectCharset = m.Subject, charsetUTF8
	}
	plan.Addresses = append(plan.Addresses, &pb.HostMmsAddress{Address: from, Type: AddrFrom, Charset: charsetUTF8})
	for _, a := range m.To {
		plan.Addresses = append(plan.Addresses, &pb.HostMmsAddress{Address: a, Type: AddrTo, Charset: charsetUTF8})
	}
	for _, a := range m.Cc {
		plan.Addresses = append(plan.Addresses, &pb.HostMmsAddress{Address: a, Type: AddrCc, Charset: charsetUTF8})
	}
	if len(plan.ThreadAddresses) == 0 {
		plan.ThreadAddresses = []string{from}
	}
	return plan
}

// NotificationPlan is the m_type=130 row for a notification: st and retr_st null
// (not tried).
func NotificationPlan(n *pb.MmsNotification, transactionID string, subID int32, now time.Time) *pb.HostMmsStoreRequest {
	from := n.Sender
	if from == "" {
		from = InsertAddressToken
	}
	plan := &pb.HostMmsStoreRequest{
		Box: BoxInbox, MessageType: TypeNotificationInd, DateS: now.Unix(), TransactionId: transactionID,
		ContentLocation: n.ContentLocation, Size: n.Size, ExpiryS: n.ExpiryMs / 1000, SubId: subID,
		Addresses:       []*pb.HostMmsAddress{{Address: from, Type: AddrFrom, Charset: charsetUTF8}},
		ThreadAddresses: []string{from}, Version: rowVersion,
	}
	if n.Subject != "" {
		plan.Subject, plan.SubjectCharset = n.Subject, charsetUTF8
	}
	return plan
}

// OutboxPlan is the outbox row for an m-send-req we are about to send: read, every
// part with its bytes, the thread of the recipients.
func OutboxPlan(req *SendReq, size int, subID int32, now time.Time) *pb.HostMmsStoreRequest {
	plan := &pb.HostMmsStoreRequest{
		Box: BoxOutbox, MessageType: TypeSendReq, DateS: now.Unix(), TransactionId: req.TransactionID,
		ContentType: MediaRelated, Size: int64(size), Read: true, SubId: subID,
		Parts: partRows(req.Parts()), Priority: priorityNormal, MessageClass: classPersonal, Version: rowVersion,
	}
	if s := strings.TrimSpace(req.Subject); s != "" {
		plan.Subject, plan.SubjectCharset = s, charsetUTF8
	}
	plan.Addresses = append(plan.Addresses, &pb.HostMmsAddress{Address: InsertAddressToken, Type: AddrFrom, Charset: charsetUTF8})
	for _, to := range req.To {
		plan.Addresses = append(plan.Addresses, &pb.HostMmsAddress{Address: to, Type: AddrTo, Charset: charsetUTF8})
	}
	plan.ThreadAddresses = append([]string(nil), req.To...)
	return plan
}
