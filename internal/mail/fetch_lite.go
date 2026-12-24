package mail

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/emersion/go-imap/v2"
)

// maxInlineImageBytes is the largest inline image (signature logos, pasted
// screenshots) kept when caching a message without its attachments.
const maxInlineImageBytes = 300 * 1024

// FetchMessageLite fetches a message without its large attachments. It reads
// the BODYSTRUCTURE first, then downloads only the headers, the text/plain and
// text/html parts and small inline images, and rebuilds a valid RFC822
// message from them. Skipped parts keep their MIME headers (so file names are
// still listed) with an empty body. Falls back to a full fetch when the
// structure can't be rebuilt (single-part message, missing boundary).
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

	// Second round trip: MIME headers of every part, bodies of the kept ones.
	type partReq struct {
		mime, body *imap.FetchItemBodySection
	}
	reqs := map[string]*partReq{}
	var sections []*imap.FetchItemBodySection
	root.Walk(func(path []int, part imap.BodyStructure) bool {
		if len(path) == 0 {
			return true
		}
		r := &partReq{mime: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierMIME, Part: path, Peek: true}}
		sections = append(sections, r.mime)
		if sp, ok := part.(*imap.BodyStructureSinglePart); ok && keepPart(sp) {
			r.body = &imap.FetchItemBodySection{Part: path, Peek: true}
			sections = append(sections, r.body)
		}
		reqs[pathKey(path)] = r
		return true
	})
	msgs, err = c.imap.Fetch(uidSet, &imap.FetchOptions{UID: true, BodySection: sections}).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetching parts: %w", err)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("message not found: UID %d", uid)
	}
	data := msgs[0].BodySection

	var out bytes.Buffer
	out.Write(topHeader)
	var write func(mp *imap.BodyStructureMultiPart, path []int)
	write = func(mp *imap.BodyStructureMultiPart, path []int) {
		boundary := mp.Extended.Params["boundary"]
		for i, child := range mp.Children {
			p := append(append([]int{}, path...), i+1)
			r := reqs[pathKey(p)]
			out.WriteString("--" + boundary + "\r\n")
			if r != nil {
				out.Write(findSection(data, r.mime))
			}
			switch ch := child.(type) {
			case *imap.BodyStructureMultiPart:
				write(ch, p)
			default:
				if r != nil && r.body != nil {
					out.Write(findSection(data, r.body))
				}
			}
			out.WriteString("\r\n")
		}
		out.WriteString("--" + boundary + "--\r\n")
	}
	write(root, nil)
	return out.Bytes(), nil
}

// keepPart reports whether a leaf is worth caching: readable text that isn't
// an attachment, or a small image (signatures, inline screenshots).
func keepPart(sp *imap.BodyStructureSinglePart) bool {
	disp := ""
	if d := sp.Disposition(); d != nil {
		disp = strings.ToLower(d.Value)
	}
	switch strings.ToLower(sp.Type) {
	case "text":
		sub := strings.ToLower(sp.Subtype)
		return (sub == "plain" || sub == "html") && disp != "attachment"
	case "image":
		return sp.Size <= maxInlineImageBytes && (disp == "inline" || sp.ID != "")
	}
	return false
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