package android

import pb "github.com/Alex4386/scr01tray/proto/scr01v1"

// Delivery says where a message stands, from Telephony's type (box) and status
// columns. status is the TP-Status a delivery report gave, or -1 for none: below 32
// delivered, below 64 still pending, from 64 failed.
func Delivery(box pb.MessageBox, rawStatus int32) pb.Delivery {
	switch box {
	case pb.MessageBox_MESSAGE_BOX_INBOX:
		return pb.Delivery_DELIVERY_RECEIVED
	case pb.MessageBox_MESSAGE_BOX_OUTBOX, pb.MessageBox_MESSAGE_BOX_QUEUED:
		return pb.Delivery_DELIVERY_SENDING
	case pb.MessageBox_MESSAGE_BOX_FAILED:
		return pb.Delivery_DELIVERY_FAILED
	case pb.MessageBox_MESSAGE_BOX_SENT:
		switch {
		case rawStatus < 0:
			return pb.Delivery_DELIVERY_SENT
		case rawStatus < 32:
			return pb.Delivery_DELIVERY_DELIVERED
		case rawStatus < 64:
			return pb.Delivery_DELIVERY_SENT
		default:
			return pb.Delivery_DELIVERY_FAILED
		}
	}
	return pb.Delivery_DELIVERY_UNSPECIFIED
}
