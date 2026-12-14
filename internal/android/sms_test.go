package android

import (
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

func TestDelivery(t *testing.T) {
	for _, test := range []struct {
		box    pb.MessageBox
		status int32
		want   pb.Delivery
	}{
		{pb.MessageBox_MESSAGE_BOX_INBOX, -1, pb.Delivery_DELIVERY_RECEIVED},
		{pb.MessageBox_MESSAGE_BOX_OUTBOX, 32, pb.Delivery_DELIVERY_SENDING},
		{pb.MessageBox_MESSAGE_BOX_QUEUED, -1, pb.Delivery_DELIVERY_SENDING},
		{pb.MessageBox_MESSAGE_BOX_FAILED, -1, pb.Delivery_DELIVERY_FAILED},
		{pb.MessageBox_MESSAGE_BOX_SENT, -1, pb.Delivery_DELIVERY_SENT},
		{pb.MessageBox_MESSAGE_BOX_SENT, 32, pb.Delivery_DELIVERY_SENT},
		{pb.MessageBox_MESSAGE_BOX_SENT, 63, pb.Delivery_DELIVERY_SENT},
		{pb.MessageBox_MESSAGE_BOX_SENT, 0, pb.Delivery_DELIVERY_DELIVERED},
		{pb.MessageBox_MESSAGE_BOX_SENT, 31, pb.Delivery_DELIVERY_DELIVERED},
		{pb.MessageBox_MESSAGE_BOX_SENT, 64, pb.Delivery_DELIVERY_FAILED},
		{pb.MessageBox_MESSAGE_BOX_DRAFT, -1, pb.Delivery_DELIVERY_UNSPECIFIED},
		{pb.MessageBox_MESSAGE_BOX_UNSPECIFIED, 0, pb.Delivery_DELIVERY_UNSPECIFIED},
	} {
		if got := Delivery(test.box, test.status); got != test.want {
			t.Errorf("%v %d: got %v, want %v", test.box, test.status, got, test.want)
		}
	}
}
