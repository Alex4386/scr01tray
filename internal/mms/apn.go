package mms

import (
	"strconv"
	"strings"
)

// The MMS APN step (root): LG U+'s internet APN gets the mms type and its MMSC, so
// Android's MmsService finds an APN for MMS. The original values are recorded once and
// put back when the setting goes off, only if the row still reads what we wrote.
const (
	// LGUPlusNumeric is LG U+'s MCC+MNC.
	LGUPlusNumeric = "45006"
	LGUPlusAPN     = "internet.lguplus.co.kr"
	// LGUPlusMMSC needs no proxy (Samsung Korea's settings page).
	LGUPlusMMSC = "http://omammsc.uplus.co.kr:9084"
)

const apnProjection = "_id:numeric:apn:type:mmsc:mmsproxy:mmsport"

var apnColumns = []string{"_id", "numeric", "apn", "type", "mmsc", "mmsproxy", "mmsport"}

// APNRow is one telephony/carriers row as `content query` printed it. Null values are
// empty with the Null flag.
type APNRow struct {
	ID, Numeric, APN, Type, MMSC string
	MMSCNull                     bool
}

// APNRecord is what apn.orig or apn.applied keeps.
type APNRecord struct {
	ID, Type, MMSC string
	MMSCNull       bool
	Present        bool
}

// APNProbe is what APNProbeCommand found.
type APNProbe struct {
	// Preferred is the preferred APN row, when one is set.
	Preferred *APNRow
	// Candidates are LG U+'s current internet rows (when no APN is preferred).
	Candidates []APNRow
	Orig       APNRecord
	Applied    APNRecord
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// APNProbeCommand reads the preferred APN, LG U+'s internet rows, and the records in
// dir (read only).
func APNProbeCommand(dir string) string {
	return "echo @@pref; content query --uri content://telephony/carriers/preferapn --projection " + apnProjection + " 2>&1; " +
		"echo @@all; content query --uri content://telephony/carriers --projection " + apnProjection +
		` --where "numeric='` + LGUPlusNumeric + `' AND apn='` + LGUPlusAPN + `' AND current=1" 2>&1; ` +
		"echo @@orig; cat " + dir + "/apn.orig 2>/dev/null; echo @@applied; cat " + dir + "/apn.applied 2>/dev/null; echo @@end"
}

// ParseAPNProbe reads APNProbeCommand's output.
func ParseAPNProbe(output string) APNProbe {
	var p APNProbe
	section := ""
	var orig, applied []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "@@") {
			section = strings.TrimPrefix(line, "@@")
			continue
		}
		switch section {
		case "pref", "all":
			row, ok := parseAPNRow(line)
			if !ok {
				continue
			}
			if section == "pref" {
				if p.Preferred == nil {
					p.Preferred = &row
				}
			} else {
				p.Candidates = append(p.Candidates, row)
			}
		case "orig":
			orig = append(orig, line)
		case "applied":
			applied = append(applied, line)
		}
	}
	p.Orig = parseRecord(orig)
	p.Applied = parseRecord(applied)
	return p
}

// parseAPNRow reads "Row: 0 _id=3, numeric=45006, apn=..., type=default,mms, mmsc=NULL, ...":
// the columns come in the projection's order, and type may hold commas.
func parseAPNRow(line string) (APNRow, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Row: ")
	if !ok {
		return APNRow{}, false
	}
	_, rest, ok = strings.Cut(rest, " ")
	if !ok {
		return APNRow{}, false
	}
	values := map[string]string{}
	for i, column := range apnColumns {
		prefix := column + "="
		if i > 0 {
			prefix = ", " + prefix
		}
		if !strings.HasPrefix(rest, prefix) {
			return APNRow{}, false
		}
		rest = rest[len(prefix):]
		end := len(rest)
		if i+1 < len(apnColumns) {
			end = strings.Index(rest, ", "+apnColumns[i+1]+"=")
			if end < 0 {
				return APNRow{}, false
			}
		}
		values[column] = rest[:end]
		rest = rest[end:]
	}
	row := APNRow{ID: values["_id"], Numeric: values["numeric"], APN: values["apn"], Type: values["type"], MMSC: values["mmsc"]}
	if row.Type == "NULL" {
		row.Type = ""
	}
	if row.MMSC == "NULL" {
		row.MMSC, row.MMSCNull = "", true
	}
	if _, err := strconv.ParseUint(row.ID, 10, 63); err != nil {
		return APNRow{}, false
	}
	return row, true
}

func parseRecord(lines []string) APNRecord {
	var r APNRecord
	for _, line := range lines {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "id":
			r.ID, r.Present = value, true
		case "type":
			r.Type = value
		case "mmsc":
			r.MMSC = value
		case "mmsc_null":
			r.MMSCNull = value == "1"
		}
	}
	if _, err := strconv.ParseUint(r.ID, 10, 63); err != nil {
		return APNRecord{}
	}
	return r
}

// HasMMSType says whether an APN type list covers MMS: the mms token, *, or empty
// (Android takes an empty type as every type).
func HasMMSType(types string) bool {
	if strings.TrimSpace(types) == "" {
		return true
	}
	for _, t := range strings.Split(types, ",") {
		t = strings.TrimSpace(t)
		if t == "mms" || t == "*" {
			return true
		}
	}
	return false
}

func sameMMSC(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(b, "/")
}

// APNPlan is what to do.
type APNPlan struct {
	// Ready: the APN already carries mms and the MMSC; nothing to do.
	Ready bool
	// Apply: write Type (and the MMSC when SetMMSC) to Row.
	Apply   bool
	Row     APNRow
	Type    string
	SetMMSC bool
	// Detail says why nothing can be done.
	Detail string
}

// The row PlanAPN works on: the preferred APN, or the one LG U+ internet row.
func (p APNProbe) row() (APNRow, string) {
	if p.Preferred != nil {
		return *p.Preferred, ""
	}
	var rows []APNRow
	for _, r := range p.Candidates {
		if strings.EqualFold(r.APN, LGUPlusAPN) && !strings.EqualFold(strings.TrimSpace(r.Type), "ims") {
			rows = append(rows, r)
		}
	}
	switch len(rows) {
	case 1:
		return rows[0], ""
	case 0:
		return APNRow{}, "Couldn't find LG U+'s APN"
	}
	return APNRow{}, "Several LG U+ APNs and none preferred: set one in Access Point Names"
}

// PlanAPN decides the APN step (pure).
func PlanAPN(p APNProbe) APNPlan {
	row, detail := p.row()
	if detail != "" {
		return APNPlan{Detail: detail}
	}
	if row.Numeric != LGUPlusNumeric || !strings.EqualFold(row.APN, LGUPlusAPN) {
		return APNPlan{Detail: "MMS setup knows only LG U+'s APN"}
	}
	hasType, hasMMSC := HasMMSType(row.Type), sameMMSC(row.MMSC, LGUPlusMMSC)
	if hasType && hasMMSC {
		return APNPlan{Ready: true, Row: row}
	}
	plan := APNPlan{Apply: true, Row: row, Type: row.Type, SetMMSC: !hasMMSC}
	if !hasType {
		plan.Type = strings.TrimRight(strings.TrimSpace(row.Type), ",") + ",mms"
	}
	return plan
}

// bindValue escapes a value for `content --bind` (backslash and colon), then quotes it
// for the shell.
func bind(column, kind, value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, ":", `\:`)
	return "--bind " + shellQuote(column+":"+kind+":"+value)
}

func recordLines(id, types, mmsc string, null bool) string {
	lines := []string{"id=" + id, "type=" + types}
	if null {
		lines = append(lines, "mmsc_null=1")
	} else {
		lines = append(lines, "mmsc="+mmsc)
	}
	quoted := make([]string, len(lines))
	for i, l := range lines {
		quoted[i] = shellQuote(l)
	}
	return "printf '%s\\n' " + strings.Join(quoted, " ")
}

// APNApplyCommand records the row's original values (once per row) in dir/apn.orig,
// updates it, and records what it wrote in dir/apn.applied.
func APNApplyCommand(dir string, plan APNPlan, orig APNRecord) string {
	row := plan.Row
	var commands []string
	commands = append(commands, "mkdir -p "+dir)
	if !orig.Present || orig.ID != row.ID {
		commands = append(commands, recordLines(row.ID, row.Type, row.MMSC, row.MMSCNull)+" > "+dir+"/apn.orig")
	}
	update := "content update --uri content://telephony/carriers --where " + shellQuote("_id="+row.ID) + " " + bind("type", "s", plan.Type)
	mmsc, null := row.MMSC, row.MMSCNull
	if plan.SetMMSC {
		update += " " + bind("mmsc", "s", LGUPlusMMSC)
		mmsc, null = LGUPlusMMSC, false
	}
	commands = append(commands, update, recordLines(row.ID, plan.Type, mmsc, null)+" > "+dir+"/apn.applied")
	return strings.Join(commands, " && ")
}

// Matches says whether a row reads what a record says.
func (r APNRecord) Matches(row APNRow) bool {
	if !r.Present || r.ID != row.ID || r.Type != row.Type {
		return false
	}
	if r.MMSCNull || row.MMSCNull {
		return r.MMSCNull == row.MMSCNull
	}
	return r.MMSC == row.MMSC
}

// FindRow is the row with this id among what the probe read.
func (p APNProbe) FindRow(id string) (APNRow, bool) {
	if p.Preferred != nil && p.Preferred.ID == id {
		return *p.Preferred, true
	}
	for _, r := range p.Candidates {
		if r.ID == id {
			return r, true
		}
	}
	return APNRow{}, false
}

// APNRestoreCommand puts apn.orig's values back on its row and removes the records.
func APNRestoreCommand(dir string, orig APNRecord) string {
	update := "content update --uri content://telephony/carriers --where " + shellQuote("_id="+orig.ID) + " " + bind("type", "s", orig.Type)
	if orig.MMSCNull {
		update += " " + bind("mmsc", "n", "")
	} else {
		update += " " + bind("mmsc", "s", orig.MMSC)
	}
	return update + " && " + APNForgetCommand(dir)
}

// APNForgetCommand removes the records without touching the APN.
func APNForgetCommand(dir string) string {
	return "rm -f " + dir + "/apn.orig " + dir + "/apn.applied"
}
