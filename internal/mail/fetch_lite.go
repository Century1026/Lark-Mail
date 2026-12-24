package mail

import (
	"bytes"
	"fmt"
	"mime"
	"sort"
	"strings"

	"github.com/emersion/go-imap/v2"
)

// maxLiteFetchSections is the largest number of BODY sections requested in a
// single UID FETCH. Lark IMAP has been observed rejecting large multi-section
// FETCHes with "NO bad request".
const maxLiteFetchSections = 8

// FetchMessageLite fetches a message without attachments or inline images. It
// reads the BODYSTRUCTURE first, then downloads only the headers and the
// readable text/plain and text/html parts, and rebuilds a valid RFC822
// message from them. Skipped parts keep MIME headers synthesized from
// BODYSTRUCTURE (so file names are still listed) with an empty body. Falls
// back to a full fetch when the structure can't be rebuilt (single-part
// message, missing boundary) or when fetching the kept text parts fails.
func (c *Client) FetchMessageLite(uid imap.UID) ([]byte, error) {
	uidSet := imap.UIDSetNum(uid)
	header := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
	msgs, err := c.imap.Fetch(uidSet, &imap.FetchOptions{
		UID:           true,
		BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		BodySection:   []*imap.FetchItemBodySection{header},
	}).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetching structure: %w", err)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("message not found: UID %d", uid)
	}
	root, ok := msgs[0].BodyStructure.(*imap.BodyStructureMultiPart)
	if !ok || !hasBoundaries(root) {
		body, _, err := c.FetchMessage(uid)
		return body, err
	}
	topHeader := findSection(msgs[0].BodySection, header)

	sections := liteBodySections(root)
	bodies, err := c.fetchBodySections(uid, sections)
	if err != nil {
		// A multi-section FETCH can fail on servers that cap the number of
		// parts in one command. Retry one section at a time, then fall back
		// to a full RFC822 fetch so a single awkward message cannot abort sync.
		bodies, err = c.fetchBodySectionsOneByOne(uid, sections)
		if err != nil {
			body, _, ferr := c.FetchMessage(uid)
			if ferr != nil {
				return nil, fmt.Errorf("fetching parts: %w", err)
			}
			return body, nil
		}
	}

	partBodies := map[string][]byte{}
	for _, sec := range sections {
		partBodies[pathKey(sec.Part)] = findSection(bodies, sec)
	}
	return rebuildLiteMessage(topHeader, root, partBodies), nil
}

// keepPart reports whether a leaf is worth caching: readable text that isn't
// an attachment. Inline images, other binary parts, and attachments are skipped.
func keepPart(sp *imap.BodyStructureSinglePart) bool {
	disp := ""
	if d := sp.Disposition(); d != nil {
		disp = strings.ToLower(d.Value)
	}
	if strings.ToLower(sp.Type) != "text" {
		return false
	}
	sub := strings.ToLower(sp.Subtype)
	return (sub == "plain" || sub == "html") && disp != "attachment"
}

// liteBodySections returns BODY.PEEK[<part>] items for the readable text
// leaves that FetchMessageLite keeps. MIME headers are not requested: they
// are synthesized from BODYSTRUCTURE so a message with dozens of inline
// images does not produce a huge UID FETCH.
func liteBodySections(root *imap.BodyStructureMultiPart) []*imap.FetchItemBodySection {
	var sections []*imap.FetchItemBodySection
	root.Walk(func(path []int, part imap.BodyStructure) bool {
		if len(path) == 0 {
			return true
		}
		if sp, ok := part.(*imap.BodyStructureSinglePart); ok && keepPart(sp) {
			p := append([]int{}, path...)
			sections = append(sections, &imap.FetchItemBodySection{Part: p, Peek: true})
		}
		return true
	})
	return sections
}

func (c *Client) fetchBodySections(uid imap.UID, sections []*imap.FetchItemBodySection) (map[*imap.FetchItemBodySection][]byte, error) {
	merged := map[*imap.FetchItemBodySection][]byte{}
	if len(sections) == 0 {
		return merged, nil
	}
	uidSet := imap.UIDSetNum(uid)
	for i := 0; i < len(sections); i += maxLiteFetchSections {
		end := i + maxLiteFetchSections
		if end > len(sections) {
			end = len(sections)
		}
		msgs, err := c.imap.Fetch(uidSet, &imap.FetchOptions{
			UID:         true,
			BodySection: sections[i:end],
		}).Collect()
		if err != nil {
			return nil, err
		}
		if len(msgs) == 0 {
			return nil, fmt.Errorf("message not found: UID %d", uid)
		}
		for k, v := range msgs[0].BodySection {
			merged[k] = v
		}
	}
	return merged, nil
}

func (c *Client) fetchBodySectionsOneByOne(uid imap.UID, sections []*imap.FetchItemBodySection) (map[*imap.FetchItemBodySection][]byte, error) {
	merged := map[*imap.FetchItemBodySection][]byte{}
	for _, sec := range sections {
		got, err := c.fetchBodySections(uid, []*imap.FetchItemBodySection{sec})
		if err != nil {
			return nil, err
		}
		for k, v := range got {
			merged[k] = v
		}
	}
	return merged, nil
}

// rebuildLiteMessage reconstructs an RFC822 message from the top-level header,
// BODYSTRUCTURE, and the fetched bodies of kept text parts. Skipped parts are
// written with synthesized MIME headers and an empty body.
func rebuildLiteMessage(topHeader []byte, root *imap.BodyStructureMultiPart, bodies map[string][]byte) []byte {
	var out bytes.Buffer
	out.Write(ensureHeaderBodySeparator(topHeader))
	var write func(mp *imap.BodyStructureMultiPart, path []int)
	write = func(mp *imap.BodyStructureMultiPart, path []int) {
		boundary := mp.Extended.Params["boundary"]
		for i, child := range mp.Children {
			p := append(append([]int{}, path...), i+1)
			out.WriteString("--" + boundary + "\r\n")
			out.Write(mimeHeaderFromStructure(child))
			switch ch := child.(type) {
			case *imap.BodyStructureMultiPart:
				write(ch, p)
			default:
				if sp, ok := child.(*imap.BodyStructureSinglePart); ok && keepPart(sp) {
					out.Write(bodies[pathKey(p)])
				}
			}
			out.WriteString("\r\n")
		}
		out.WriteString("--" + boundary + "--\r\n")
	}
	write(root, nil)
	return out.Bytes()
}

func ensureHeaderBodySeparator(header []byte) []byte {
	if len(header) == 0 {
		return []byte("\r\n")
	}
	if bytes.HasSuffix(header, []byte("\r\n\r\n")) || bytes.HasSuffix(header, []byte("\n\n")) {
		return header
	}
	if bytes.HasSuffix(header, []byte("\n")) {
		return append(append([]byte{}, header...), '\n')
	}
	return append(append([]byte{}, header...), '\r', '\n', '\r', '\n')
}

// mimeHeaderFromStructure builds a part's MIME header block from BODYSTRUCTURE
// so skipped attachments and images still expose Content-Type, filename, and
// Content-Disposition to ParseMessage.
func mimeHeaderFromStructure(part imap.BodyStructure) []byte {
	var b strings.Builder
	switch p := part.(type) {
	case *imap.BodyStructureMultiPart:
		params := map[string]string{}
		if p.Extended != nil {
			for k, v := range p.Extended.Params {
				params[k] = v
			}
		}
		mediaType := p.MediaType()
		if mediaType == "multipart/" {
			mediaType = "multipart/mixed"
		}
		writeContentType(&b, mediaType, params)
		writeDisposition(&b, p.Disposition())
		writeLanguageLocation(&b, multiPartLanguage(p), multiPartLocation(p))
	case *imap.BodyStructureSinglePart:
		mediaType := p.MediaType()
		if mediaType == "/" {
			mediaType = "text/plain"
		}
		writeContentType(&b, mediaType, p.Params)
		if p.Encoding != "" {
			b.WriteString("Content-Transfer-Encoding: ")
			b.WriteString(p.Encoding)
			b.WriteString("\r\n")
		}
		if id := formatContentID(p.ID); id != "" {
			b.WriteString("Content-ID: ")
			b.WriteString(id)
			b.WriteString("\r\n")
		}
		if p.Description != "" {
			b.WriteString("Content-Description: ")
			b.WriteString(p.Description)
			b.WriteString("\r\n")
		}
		writeDisposition(&b, p.Disposition())
		if p.Extended != nil {
			writeLanguageLocation(&b, p.Extended.Language, p.Extended.Location)
		}
	}
	b.WriteString("\r\n")
	return []byte(b.String())
}

func writeContentType(b *strings.Builder, mediaType string, params map[string]string) {
	b.WriteString("Content-Type: ")
	formatted := mime.FormatMediaType(mediaType, params)
	if formatted == "" {
		formatted = mediaType
	}
	b.WriteString(formatted)
	b.WriteString("\r\n")
}

func writeDisposition(b *strings.Builder, d *imap.BodyStructureDisposition) {
	if d == nil || d.Value == "" {
		return
	}
	b.WriteString("Content-Disposition: ")
	b.WriteString(d.Value)
	if len(d.Params) > 0 {
		keys := make([]string, 0, len(d.Params))
		for k := range d.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("; ")
			b.WriteString(k)
			b.WriteString("=")
			b.WriteString(quoteMIMEParam(d.Params[k]))
		}
	}
	b.WriteString("\r\n")
}

func writeLanguageLocation(b *strings.Builder, language []string, location string) {
	if len(language) > 0 {
		b.WriteString("Content-Language: ")
		b.WriteString(strings.Join(language, ", "))
		b.WriteString("\r\n")
	}
	if location != "" {
		b.WriteString("Content-Location: ")
		b.WriteString(location)
		b.WriteString("\r\n")
	}
}

func multiPartLanguage(p *imap.BodyStructureMultiPart) []string {
	if p.Extended == nil {
		return nil
	}
	return p.Extended.Language
}

func multiPartLocation(p *imap.BodyStructureMultiPart) string {
	if p.Extended == nil {
		return ""
	}
	return p.Extended.Location
}

func formatContentID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "<") && strings.HasSuffix(id, ">") {
		return id
	}
	return "<" + strings.Trim(id, "<>") + ">"
}

func quoteMIMEParam(v string) string {
	if formatted := mime.FormatMediaType("application/octet-stream", map[string]string{"filename": v}); formatted != "" {
		if i := strings.Index(formatted, "filename="); i >= 0 {
			return formatted[i+len("filename="):]
		}
		if i := strings.Index(formatted, "filename*="); i >= 0 {
			return formatted[i+len("filename*="):]
		}
	}
	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
}

func hasBoundaries(mp *imap.BodyStructureMultiPart) bool {
	if mp.Extended == nil || mp.Extended.Params["boundary"] == "" {
		return false
	}
	for _, ch := range mp.Children {
		if sub, ok := ch.(*imap.BodyStructureMultiPart); ok && !hasBoundaries(sub) {
			return false
		}
	}
	return true
}

func pathKey(path []int) string {
	return strings.Trim(strings.Join(strings.Fields(fmt.Sprint(path)), "."), "[]")
}

// findSection looks up a fetched body section by value: the client keys the
// result map by the section it parsed from the response, not by the pointer
// we passed in.
func findSection(m map[*imap.FetchItemBodySection][]byte, want *imap.FetchItemBodySection) []byte {
	if b, ok := m[want]; ok {
		return b
	}
	for k, b := range m {
		if k.Specifier == want.Specifier && pathKey(k.Part) == pathKey(want.Part) {
			return b
		}
	}
	return nil
}
