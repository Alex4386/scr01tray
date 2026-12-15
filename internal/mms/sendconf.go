package mms

import "time"

// SendConf is what an m-send-conf says.
type SendConf struct {
	TransactionID  string
	ResponseStatus int
	ResponseText   string
	MessageID      string
}

// OK says the MMSC took the message.
func (c *SendConf) OK() bool { return c.ResponseStatus == ResponseOK }

// DecodeSendConf reads an m-send-conf (EXTRA_MMS_DATA after a send).
func DecodeSendConf(pdu []byte) (*SendConf, error) {
	if len(pdu) > MaxPDUBytes {
		return nil, ErrMalformed
	}
	m, err := parseHeaders(&reader{data: pdu}, time.Now())
	if err != nil {
		return nil, err
	}
	if m.Type != TypeSendConf {
		return nil, ErrMalformed
	}
	return &SendConf{
		TransactionID: m.TransactionID, ResponseStatus: m.ResponseStatus,
		ResponseText: m.ResponseText, MessageID: m.MessageID,
	}, nil
}
