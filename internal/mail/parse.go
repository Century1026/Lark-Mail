package mail

import (
	"bytes"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset"
)

// ParsedMessage is a readable summary of a raw RFC822 message.
type ParsedMessage struct {
	To          string   `json:"to,omitempty"`
	Cc          string   `json:"cc,omitempty"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"`
}

// ParseMessage decodes the text body (text/plain, falling back to stripped
// HTML), the To/Cc headers and the names of attached files.
func ParseMessage(raw []byte) ParsedMessage {
	p := ParsedMessage{Text: extractTextBody(raw)}
	ent, err := message.Read(bytes.NewReader(raw))
	if err != nil && ent == nil {
		return p
	}
	p.To = decodeHeader(ent.Header.Get("To"))
	p.Cc = decodeHeader(ent.Header.Get("Cc"))

	var walk func(e *message.Entity)
	walk = func(e *message.Entity) {
		if mr := e.MultipartReader(); mr != nil {
			for {
				part, err := mr.NextPart()
				if err != nil {
					return
				}
				walk(part)
			}
		}
		disp, params, _ := e.Header.ContentDisposition()
		name := params["filename"]
		if name == "" {
			_, ctParams, _ := e.Header.ContentType()
			name = ctParams["name"]
		}
		// Skip inline images (signatures, logos); keep real attachments.
		if name != "" && disp != "inline" {
			p.Attachments = append(p.Attachments, name)
		}
	}
	walk(ent)
	return p
}

func decodeHeader(v string) string {
	if v == "" {
		return ""
	}
	h := message.Header{}
	h.Set("X", v)
	if s, err := h.Text("X"); err == nil {
		v = s
	}
	return strings.Join(strings.Fields(v), " ")
}
