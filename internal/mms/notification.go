// Package mms reads and writes MMS PDUs (OMA MMS Encapsulation over WSP): the
// notification an MMSC pushes (m-notification-ind), the message a download brings
// (m-retrieve-conf), the message we send (m-send-req) and its answer (m-send-conf),
// and the acknowledgements. It also holds the pure decisions around them: SMS or MMS,
// the size budget, the Telephony rows to write and what their status columns mean, and
// the MMS APN step's commands. Nothing here touches the device.
package mms

import (
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// DecodeNotificationInd reads an m-notification-ind's transaction id, sender,
// subject, expiry, size and content location.
func DecodeNotificationInd(pdu []byte) (*pb.MmsNotification, error) {
	return decodeNotification(pdu, time.Now())
}

func decodeNotification(pdu []byte, now time.Time) (*pb.MmsNotification, error) {
	r := &reader{data: pdu}
	n := &pb.MmsNotification{}
	sawType := false
	for !r.done() {
		field, err := r.byte()
		if err != nil {
			return nil, err
		}
		if field < 0x80 {
			// An application header: a token-text name and a text value.
			if _, err := r.text(); err != nil {
				return nil, err
			}
			if _, err := r.text(); err != nil {
				return nil, err
			}
			continue
		}
		switch field {
		case fieldMessageType:
			value, err := r.byte()
			if err != nil {
				return nil, err
			}
			if value != notificationInd {
				return nil, ErrNotNotification
			}
			sawType = true
		case fieldTransactionID:
			if n.TransactionId, err = r.text(); err != nil {
				return nil, err
			}
		case fieldContentLocation:
			if n.ContentLocation, err = r.text(); err != nil {
				return nil, err
			}
		case fieldSubject:
			if n.Subject, err = r.encodedString(); err != nil {
				return nil, err
			}
		case fieldMessageSize:
			size, err := r.longInteger()
			if err != nil {
				return nil, err
			}
			n.Size = int64(size)
		case fieldFrom:
			if n.Sender, err = r.from(); err != nil {
				return nil, err
			}
		case fieldExpiry:
			if n.ExpiryMs, err = r.expiry(now); err != nil {
				return nil, err
			}
		default:
			if err := r.skipValue(); err != nil {
				return nil, err
			}
		}
	}
	if !sawType {
		return nil, ErrNotNotification
	}
	return n, nil
}

// from: a value length, then the address-present token and an encoded string, or
// the insert-address token (no sender given).
func (r *reader) from() (string, error) {
	length, err := r.valueLength()
	if err != nil {
		return "", err
	}
	body, err := r.take(length)
	if err != nil {
		return "", err
	}
	if len(body) == 0 || body[0] != tokenAddressPresent {
		return "", nil
	}
	inner := &reader{data: body[1:]}
	address, err := inner.encodedString()
	if err != nil {
		return "", err
	}
	// "+821012345678/TYPE=PLMN"
	return DecodeAddress(address), nil
}

// expiry: a value length, then an absolute date (seconds) or a delta from now.
func (r *reader) expiry(now time.Time) (int64, error) {
	length, err := r.valueLength()
	if err != nil {
		return 0, err
	}
	body, err := r.take(length)
	if err != nil {
		return 0, err
	}
	if len(body) == 0 {
		return 0, ErrTruncated
	}
	inner := &reader{data: body[1:]}
	seconds, err := inner.longInteger()
	if err != nil {
		return 0, err
	}
	if body[0] == tokenAbsolute {
		return int64(seconds) * 1000, nil
	}
	return now.Add(time.Duration(seconds) * time.Second).UnixMilli(), nil
}
