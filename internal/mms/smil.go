package mms

import (
	"strings"
)

// smil lays out the message for phones that follow SMIL: one slide per image (image
// region on top, text below), the text on the first slide; other attachments as refs.
func smil(text *Part, media []Part) string {
	var b strings.Builder
	b.WriteString(`<smil><head><layout><root-layout width="320px" height="480px"/>`)
	b.WriteString(`<region id="Image" left="0" top="0" width="320px" height="320px" fit="meet"/>`)
	b.WriteString(`<region id="Text" left="0" top="320" width="320px" height="160px" fit="meet"/>`)
	b.WriteString(`</layout></head><body>`)
	slides := 0
	textDone := text == nil
	for _, part := range media {
		b.WriteString(`<par dur="5000ms">`)
		switch {
		case strings.HasPrefix(part.ContentType, "image/"):
			b.WriteString(`<img src="` + xmlEscape(part.ContentLocation) + `" region="Image"/>`)
		default:
			b.WriteString(`<ref src="` + xmlEscape(part.ContentLocation) + `"/>`)
		}
		if !textDone {
			b.WriteString(`<text src="` + xmlEscape(text.ContentLocation) + `" region="Text"/>`)
			textDone = true
		}
		b.WriteString(`</par>`)
		slides++
	}
	if slides == 0 && text != nil {
		b.WriteString(`<par dur="5000ms"><text src="` + xmlEscape(text.ContentLocation) + `" region="Text"/></par>`)
	}
	b.WriteString(`</body></smil>`)
	return b.String()
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}
