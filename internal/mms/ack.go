package mms

// ComposeNotifyRespInd is the m-notifyresp-ind after an automatic download (status
// StatusRetrieved), or for a message we do not download now (StatusDeferred).
func ComposeNotifyRespInd(transactionID string, status int) []byte {
	w := &writer{}
	w.octet(fieldMessageType)
	w.octet(TypeNotifyRespInd)
	w.octet(fieldTransactionID)
	w.text(transactionID)
	w.octet(fieldMMSVersion)
	w.octet(version12)
	w.octet(fieldStatus)
	w.octet(byte(status))
	w.octet(fieldReportAllowed)
	w.octet(no)
	return w.buf
}

// ComposeAcknowledgeInd is the m-acknowledge-ind after a manual download: the
// transaction id from the m-retrieve-conf.
func ComposeAcknowledgeInd(transactionID string) []byte {
	w := &writer{}
	w.octet(fieldMessageType)
	w.octet(TypeAcknowledgeInd)
	w.octet(fieldTransactionID)
	w.text(transactionID)
	w.octet(fieldMMSVersion)
	w.octet(version12)
	w.octet(fieldReportAllowed)
	w.octet(no)
	return w.buf
}
