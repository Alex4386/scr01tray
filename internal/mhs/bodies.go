package mhs

// The request bodies. The SCR01 refuses (500, {"TAG":"Data"}) key sets its own web
// page never sends, so each body below copies one of the page's own requests.
// Do not merge them.

type object = map[string]any

var publicBody = object{
	"sys:carrier:s":    "",
	"sys:engbin:b":     "",
	"sys:sys_type:s":   "",
	"sys:lang:s":       "",
	"sys:debug_mode:b": "",
}

// The sign-in page's own data, which the device gives without a sign-in.
var signInInfoBody = object{
	"signin:wifi_connection:s":      "",
	"signin:device_name:s":          "",
	"signin:default_password:b":     "",
	"communication:mode:i":          "",
	"communication:hs_mode:b":       "",
	"signin:update_software:s":      "",
	"signin:first_time_to_access:b": "",
}

// Signed in, the device leaves data_usage:o out when it is asked together with the
// signal, so like the page's dashboard each goes on its own.
var strengthBody = object{
	"sys:strength:o": object{"signal_percent:s": "", "signal_strength:s": ""},
}

var usageBody = object{
	"data_usage:o": object{
		"one_month:o": object{
			"data_usage_cycle:s": "", "maximum:s": "", "hs_value:s": "", "hs_a_value:s": "",
			"total_value:s": "", "limit_value:s": "", "warning_value:s": "",
			"limit_status:b": "", "warning_status:b": "", "data_usage_counter:i": "",
		},
		"three_day:o": object{
			"data_usage_cycle:s": "", "maximum:s": "", "hs_yesterday:s": "", "hs_today:s": "",
			"hs_a_yesterday:s": "", "hs_a_today:s": "", "total_value:s": "",
			"warning_value:s": "", "warning_status:b": "", "data_usage_counter:i": "",
		},
	},
}

// The page's About > Information request.
var systemBody = object{
	"radio:conn_status:i":   "",
	"network:wifi_status:i": "",
	"sys:model:s":           "",
	"sys:serial_no:s":       "",
	"network:rep_ipaddr:o":  object{"ipv4:s": "", "ipv6:s": ""},
	"network:macaddr:s":     "",
	"radio:imei:s":          "",
	"sys:sw_version:s":      "",
	"sys:uptime:i":          "",
	"sys:wan:s":             "",
}

var simBody = object{"sys:is_sim_available:b": ""}

var batteryBody = object{"sys:battery:i": ""}

// The device count (sys:cur_device:i) is refused on this firmware: the list gives it.
var devicesBody = object{"network:connected_devices:o": object{"device_list:a": ""}}

// Read less often: they rarely change.
var (
	wifiBody = object{"wifi:ap:o": object{
		"ssid:s": "", "band:i": "", "enabled:b": "", "authentication:s": "",
		"channel:s": "", "password_indication:s": "", "ssid_stealth:b": "",
	}}
	radioBody     = object{"radio:status:o": object{"imei:s": "", "phone_num:s": ""}}
	roamingBody   = object{"communication:roaming:o": object{"roaming_services:b": "", "roaming_carrier:s": ""}}
	modelNameBody = object{"sys:model_name:s": ""}
)
