package mms

// Header fields (well-known, with the high bit set): OMA MMS Encapsulation 1.3,
// checked against AOSP's PduHeaders.
const (
	fieldBcc             = 0x81
	fieldCc              = 0x82
	fieldContentLocation = 0x83
	fieldContentType     = 0x84
	fieldDate            = 0x85
	fieldDeliveryReport  = 0x86
	fieldExpiry          = 0x88
	fieldFrom            = 0x89
	fieldMessageClass    = 0x8A
	fieldMessageID       = 0x8B
	fieldMessageType     = 0x8C
	fieldMMSVersion      = 0x8D
	fieldMessageSize     = 0x8E
	fieldPriority        = 0x8F
	fieldReadReport      = 0x90
	fieldReportAllowed   = 0x91
	fieldResponseStatus  = 0x92
	fieldResponseText    = 0x93
	fieldStatus          = 0x95
	fieldSubject         = 0x96
	fieldTo              = 0x97
	fieldTransactionID   = 0x98
	fieldRetrieveStatus  = 0x99
	fieldRetrieveText    = 0x9A
)

// Message types (X-Mms-Message-Type), as Telephony's m_type column stores them.
const (
	TypeSendReq         = 0x80
	TypeSendConf        = 0x81
	TypeNotificationInd = 0x82
	TypeNotifyRespInd   = 0x83
	TypeRetrieveConf    = 0x84
	TypeAcknowledgeInd  = 0x85
	TypeDeliveryInd     = 0x86

	notificationInd = TypeNotificationInd
)

// Values.
const (
	tokenAbsolute       = 0x80
	tokenRelative       = 0x81
	tokenAddressPresent = 0x80
	tokenInsertAddress  = 0x81

	// MMS version 1.2 as a short integer.
	version12 = 0x92

	classPersonal  = 0x80
	priorityNormal = 0x81
	yes            = 0x80
	no             = 0x81

	// X-Mms-Status in m-notifyresp-ind.
	StatusRetrieved = 0x81
	StatusRejected  = 0x82
	StatusDeferred  = 0x83

	// X-Mms-Response-Status / X-Mms-Retrieve-Status.
	ResponseOK                 = 0x80
	ResponseErrorServiceDenied = 0x82
	// TransportFailure is ours, not the MMSC's: the request never got an answer.
	// Written into resp_st / retr_st (AOSP uses 0xE0 for permanent failures too).
	TransportFailure = 0xE0

	// Telephony addr types.
	AddrBcc  = 0x81
	AddrCc   = 0x82
	AddrFrom = 0x89
	AddrTo   = 0x97

	// Telephony msg_box.
	BoxInbox  = 1
	BoxSent   = 2
	BoxOutbox = 4

	// st while a download runs (what AOSP's old Mms app wrote for "downloading").
	StatusDownloading = 0x81
)

// Part header fields and Content-Type parameters (WSP well-known codes, high bit set).
const (
	partContentLocation     = 0x8E
	partContentID           = 0xC0
	partContentDisposition  = 0xC5
	partContentDispositionD = 0xAE

	paramCharset     = 0x81
	paramType        = 0x83
	paramNameDep     = 0x85
	paramFilenameDep = 0x86
	paramTypeMR      = 0x89
	paramStartDep    = 0x8A
	paramName        = 0x97
	paramFilename    = 0x98
	paramStart       = 0x99
)

// InsertAddressToken is the From address of a message we send: the MMSC fills it in.
const InsertAddressToken = "insert-address-token"

// ContentType is a Content-Type with the parameters read here.
type ContentType struct {
	Media    string
	Charset  int
	Name     string
	Filename string
	// Multipart related: the root part's type and Content-ID.
	Type  string
	Start string
}

// Media types used here.
const (
	MediaSMIL           = "application/smil"
	MediaText           = "text/plain"
	MediaRelated        = "application/vnd.wap.multipart.related"
	MediaMixed          = "application/vnd.wap.multipart.mixed"
	MediaAlternative    = "application/vnd.wap.multipart.alternative"
	MediaJPEG           = "image/jpeg"
	MediaPNG            = "image/png"
	MediaGIF            = "image/gif"
	MediaVCard          = "text/vcard"
	MediaXVCard         = "text/x-vcard"
	mediaMultipartAny   = "application/vnd.wap.multipart.*"
	mediaMultipartPlain = "multipart/"
)

// wellKnownMediaTypes are WSP's content type assignments (AOSP PduContentTypes).
var wellKnownMediaTypes = []string{
	"*/*", "text/*", "text/html", "text/plain", "text/x-hdml", "text/x-ttml", "text/x-vcalendar",
	"text/x-vcard", "text/vnd.wap.wml", "text/vnd.wap.wmlscript", "text/vnd.wap.wta-event",
	"multipart/*", "multipart/mixed", "multipart/form-data", "multipart/byterantes",
	"multipart/alternative", "application/*", "application/java-vm",
	"application/x-www-form-urlencoded", "application/x-hdmlc", "application/vnd.wap.wmlc",
	"application/vnd.wap.wmlscriptc", "application/vnd.wap.wta-eventc", "application/vnd.wap.uaprof",
	"application/vnd.wap.wtls-ca-certificate", "application/vnd.wap.wtls-user-certificate",
	"application/x-x509-ca-cert", "application/x-x509-user-cert", "image/*", "image/gif", "image/jpeg",
	"image/tiff", "image/png", "image/vnd.wap.wbmp", "application/vnd.wap.multipart.*",
	"application/vnd.wap.multipart.mixed", "application/vnd.wap.multipart.form-data",
	"application/vnd.wap.multipart.byteranges", "application/vnd.wap.multipart.alternative",
	"application/xml", "text/xml", "application/vnd.wap.wbxml", "application/x-x968-cross-cert",
	"application/x-x968-ca-cert", "application/x-x968-user-cert", "text/vnd.wap.si",
	"application/vnd.wap.sic", "text/vnd.wap.sl", "application/vnd.wap.slc", "text/vnd.wap.co",
	"application/vnd.wap.coc", "application/vnd.wap.multipart.related", "application/vnd.wap.sia",
	"text/vnd.wap.connectivity-xml", "application/vnd.wap.connectivity-wbxml",
	"application/pkcs7-mime", "application/vnd.wap.hashed-certificate",
	"application/vnd.wap.signed-certificate", "application/vnd.wap.cert-response",
	"application/xhtml+xml", "application/wml+xml", "text/css", "application/vnd.wap.mms-message",
	"application/vnd.wap.rollover-certificate", "application/vnd.wap.locc+wbxml",
	"application/vnd.wap.loc+xml", "application/vnd.syncml.dm+wbxml", "application/vnd.syncml.dm+xml",
	"application/vnd.syncml.notification", "application/vnd.wap.xhtml+xml",
	"application/vnd.wv.csp.cir", "application/vnd.oma.dd+xml", "application/vnd.oma.drm.message",
	"application/vnd.oma.drm.content", "application/vnd.oma.drm.rights+xml",
	"application/vnd.oma.drm.rights+wbxml",
}

func wellKnownMedia(code uint64) string {
	if code < uint64(len(wellKnownMediaTypes)) {
		return wellKnownMediaTypes[code]
	}
	return "application/octet-stream"
}

// mediaCode is a media type's well-known code, or -1.
func mediaCode(media string) int {
	media = lowerASCII(media)
	for i, m := range wellKnownMediaTypes {
		if m == media {
			return i
		}
	}
	return -1
}

func isMultipart(media string) bool {
	return len(media) >= len(mediaMultipartPlain) && media[:len(mediaMultipartPlain)] == mediaMultipartPlain ||
		len(media) > len("application/vnd.wap.multipart.") && media[:len("application/vnd.wap.multipart.")] == "application/vnd.wap.multipart."
}
