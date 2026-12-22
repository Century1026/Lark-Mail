package mail

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-message"
)

var (
	htmlBodyOpenRe  = regexp.MustCompile(`(?is)<body[^>]*>`)
	htmlBodyCloseRe = regexp.MustCompile(`(?is)</body\s*>`)
	htmlStripRe     = regexp.MustCompile(`(?is)<!DOCTYPE[^>]*>|<\?xml[^>]*\?>|<head[^>]*>.*?</head\s*>|</?html[^>]*>|<script[^>]*>.*?</script\s*>`)
	htmlCIDRefRe    = regexp.MustCompile(`(?i)cid:([^"'\s>)]+)`)
)

// QuoteOriginalHTML builds an HTML quote block for a reply, the way mail
// clients do: an Outlook-style header (From / Sent / To / Cc / Subject)
// followed by the original message's own HTML. Inline images the original
// HTML references as cid:<id> are returned so they can be re-attached to
// the reply as multipart/related parts. Messages without an HTML part fall
// back to their text body. Returns "" when nothing readable is found.
func QuoteOriginalHTML(raw []byte, envelope *Envelope, fromAddr string) (string, []InlineImage) {
	ent, err := message.Read(bytes.NewReader(raw))
	if err != nil && ent == nil {
		return "", nil
	}

	var htmlBody string
	parts := map[string]InlineImage{}
	var walk func(e *message.Entity)
	walk = func(e *message.Entity) {
		if mr := e.MultipartReader(); mr != nil {
			for {
				p, err := mr.NextPart()
				if err != nil {
					return
				}
				walk(p)
			}
		}
		mt, _, _ := e.Header.ContentType()
		disp, _, _ := e.Header.ContentDisposition()
		if mt == "text/html" && disp != "attachment" && htmlBody == "" {
			if b, err := io.ReadAll(e.Body); err == nil || len(b) > 0 {
				htmlBody = string(b)
			}
			return
		}
		cid := strings.Trim(strings.TrimSpace(e.Header.Get("Content-ID")), "<>")
		if cid != "" && !strings.HasPrefix(mt, "multipart/") {
			if b, err := io.ReadAll(e.Body); err == nil && len(b) > 0 {
				parts[cid] = InlineImage{CID: cid, Data: b, ContentType: mt}
			}
		}
	}
	walk(ent)

	var inner string
	if htmlBody != "" {
		inner = htmlBody
		if loc := htmlBodyOpenRe.FindStringIndex(inner); loc != nil {
			inner = inner[loc[1]:]
		}
		if loc := htmlBodyCloseRe.FindStringIndex(inner); loc != nil {
			inner = inner[:loc[0]]
		}
		inner = htmlStripRe.ReplaceAllString(inner, "")
	} else {
		text := extractTextBody(raw)
		if text == "" {
			return "", nil
		}
		inner = textToHTML(text)
	}

	// Keep only images the quoted HTML actually references.
	var images []InlineImage
	seen := map[string]bool{}
	for _, m := range htmlCIDRefRe.FindAllStringSubmatch(inner, -1) {
		cid := m[1]
		if seen[cid] {
			continue
		}
		seen[cid] = true
		if img, ok := parts[cid]; ok {
			images = append(images, img)
		}
	}

	parsed := ParseMessage(raw)
	from := fromAddr
	subject, date := "", ""
	if envelope != nil {
		if envelope.FromName != "" {
			from = fmt.Sprintf("%s <%s>", envelope.FromName, fromAddr)
		}
		subject = envelope.Subject
		if envelope.Date != 0 {
			date = time.Unix(envelope.Date, 0).Format("Monday, January 2, 2006 3:04 PM")
		}
	}

	var b strings.Builder
	b.WriteString(`<div style="border-top:1px solid #E1E1E1;padding-top:8px;margin-top:16px">`)
	b.WriteString(`<div style="font-family:Arial,Helvetica,sans-serif;font-size:13px;color:#222222;background:#F5F5F5;padding:8px 12px;margin-bottom:10px">`)
	for _, row := range [][2]string{
		{"From", from}, {"Sent", date}, {"To", parsed.To}, {"Cc", parsed.Cc}, {"Subject", subject},
	} {
		if row[1] == "" {
			continue
		}
		b.WriteString("<b>" + row[0] + ":</b> " + stdhtml.EscapeString(row[1]) + "<br>\n")
	}
	b.WriteString("</div>\n")
	b.WriteString(inner)
	b.WriteString("</div>")
	return b.String(), images
}
