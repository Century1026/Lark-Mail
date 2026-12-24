package mail

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

func TestKeepPartReadableTextOnly(t *testing.T) {
	plain := &imap.BodyStructureSinglePart{Type: "text", Subtype: "plain"}
	html := &imap.BodyStructureSinglePart{Type: "TEXT", Subtype: "HTML"}
	attachedText := &imap.BodyStructureSinglePart{
		Type: "text", Subtype: "plain",
		Extended: &imap.BodyStructureSinglePartExt{
			Disposition: &imap.BodyStructureDisposition{Value: "attachment"},
		},
	}
	inlinePNG := &imap.BodyStructureSinglePart{
		Type: "image", Subtype: "png", Size: 1024, ID: "<logo@cid>",
		Extended: &imap.BodyStructureSinglePartExt{
			Disposition: &imap.BodyStructureDisposition{Value: "inline"},
		},
	}
	pdf := &imap.BodyStructureSinglePart{
		Type: "application", Subtype: "pdf",
		Extended: &imap.BodyStructureSinglePartExt{
			Disposition: &imap.BodyStructureDisposition{Value: "attachment", Params: map[string]string{"filename": "a.pdf"}},
		},
	}

	if !keepPart(plain) || !keepPart(html) {
		t.Fatal("expected readable text/plain and text/html to be kept")
	}
	if keepPart(attachedText) {
		t.Fatal("text attachments must not be cached as body text")
	}
	if keepPart(inlinePNG) {
		t.Fatal("inline images must be skipped")
	}
	if keepPart(pdf) {
		t.Fatal("file attachments must be skipped")
	}
}

func TestLiteBodySectionsSkipImagesAndMIME(t *testing.T) {
	root := sampleRelatedStructure(70)
	sections := liteBodySections(root)
	if len(sections) != 2 {
		t.Fatalf("expected 2 text body sections, got %d", len(sections))
	}
	for _, sec := range sections {
		if sec.Specifier != imap.PartSpecifierNone {
			t.Fatalf("did not expect MIME/header specifier, got %q for part %v", sec.Specifier, sec.Part)
		}
		if !sec.Peek {
			t.Fatal("expected BODY.PEEK")
		}
	}
	if pathKey(sections[0].Part) != "1.1" || pathKey(sections[1].Part) != "1.2" {
		t.Fatalf("unexpected text part paths: %v %v", sections[0].Part, sections[1].Part)
	}
}

func TestRebuildLiteMessageManyInlineImages(t *testing.T) {
	const imageMarker = "INLINE-PNG-PAYLOAD-SHOULD-NOT-BE-CACHED"
	plain := "Please service units 12 and 18."
	html := "<p>Please service units 12 and 18.</p>"
	root := sampleRelatedStructure(70)
	bodies := map[string][]byte{
		"1.1": []byte(plain),
		"1.2": []byte(html),
	}
	header := []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: Re: Units needing Serviced\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=\"REL\"\r\n\r\n")

	raw := rebuildLiteMessage(header, root, bodies)
	if bytes.Contains(raw, []byte(imageMarker)) {
		t.Fatal("rebuilt lite message still contains inline image payload")
	}
	if strings.Count(string(raw), "Content-Type: image/png") != 70 {
		t.Fatalf("expected synthesized headers for 70 inline images, got message:\n%s", raw[:min(len(raw), 500)])
	}

	parsed := ParseMessage(raw)
	if parsed.Text != plain {
		t.Fatalf("text mismatch: %q", parsed.Text)
	}
	if parsed.To != "b@example.com" {
		t.Fatalf("to mismatch: %q", parsed.To)
	}
	if len(parsed.Attachments) != 1 || parsed.Attachments[0] != "work-order.pdf" {
		t.Fatalf("attachments = %#v, want [work-order.pdf]", parsed.Attachments)
	}
}

func TestRebuildLiteMessageDecodesBase64Text(t *testing.T) {
	plain := "Hello café"
	root := &imap.BodyStructureMultiPart{
		Subtype: "alternative",
		Extended: &imap.BodyStructureMultiPartExt{
			Params: map[string]string{"boundary": "ALT"},
		},
		Children: []imap.BodyStructure{
			&imap.BodyStructureSinglePart{
				Type: "text", Subtype: "plain",
				Params:   map[string]string{"charset": "utf-8"},
				Encoding: "base64",
			},
			&imap.BodyStructureSinglePart{
				Type: "text", Subtype: "html",
				Params:   map[string]string{"charset": "utf-8"},
				Encoding: "base64",
			},
		},
	}
	header := []byte("Subject: hi\r\nContent-Type: multipart/alternative; boundary=\"ALT\"\r\n\r\n")
	bodies := map[string][]byte{
		"1": []byte(base64.StdEncoding.EncodeToString([]byte(plain))),
		"2": []byte(base64.StdEncoding.EncodeToString([]byte("<p>Hello café</p>"))),
	}
	parsed := ParseMessage(rebuildLiteMessage(header, root, bodies))
	if parsed.Text != plain {
		t.Fatalf("decoded text = %q, want %q", parsed.Text, plain)
	}
}

func TestFetchMessageLiteSkipsInlineImages(t *testing.T) {
	raw := sampleRelatedMessage(70, "INLINE-PNG-PAYLOAD-SHOULD-NOT-BE-CACHED")
	client, cleanup := startLiteFetchServer(t, raw)
	defer cleanup()

	got, err := client.FetchMessageLite(1)
	if err != nil {
		t.Fatalf("FetchMessageLite: %v", err)
	}
	if bytes.Contains(got, []byte("INLINE-PNG-PAYLOAD-SHOULD-NOT-BE-CACHED")) {
		t.Fatal("FetchMessageLite cached inline image payload")
	}
	parsed := ParseMessage(got)
	if !strings.Contains(parsed.Text, "Please service units 12 and 18.") {
		t.Fatalf("missing readable text: %q", parsed.Text)
	}
	if len(parsed.Attachments) != 1 || parsed.Attachments[0] != "work-order.pdf" {
		t.Fatalf("attachments = %#v", parsed.Attachments)
	}
}

func sampleRelatedStructure(imageCount int) *imap.BodyStructureMultiPart {
	alt := &imap.BodyStructureMultiPart{
		Subtype: "alternative",
		Extended: &imap.BodyStructureMultiPartExt{
			Params: map[string]string{"boundary": "ALT"},
		},
		Children: []imap.BodyStructure{
			&imap.BodyStructureSinglePart{
				Type: "text", Subtype: "plain",
				Params:   map[string]string{"charset": "utf-8"},
				Encoding: "7bit",
			},
			&imap.BodyStructureSinglePart{
				Type: "text", Subtype: "html",
				Params:   map[string]string{"charset": "utf-8"},
				Encoding: "7bit",
			},
		},
	}
	children := []imap.BodyStructure{alt}
	for i := 0; i < imageCount; i++ {
		children = append(children, &imap.BodyStructureSinglePart{
			Type: "image", Subtype: "png",
			Params:   map[string]string{"name": fmt.Sprintf("img%d.png", i)},
			ID:       fmt.Sprintf("img%d@cid", i),
			Encoding: "base64",
			Size:     2048,
			Extended: &imap.BodyStructureSinglePartExt{
				Disposition: &imap.BodyStructureDisposition{
					Value:  "inline",
					Params: map[string]string{"filename": fmt.Sprintf("img%d.png", i)},
				},
			},
		})
	}
	children = append(children, &imap.BodyStructureSinglePart{
		Type: "application", Subtype: "pdf",
		Params:   map[string]string{"name": "work-order.pdf"},
		Encoding: "base64",
		Size:     4096,
		Extended: &imap.BodyStructureSinglePartExt{
			Disposition: &imap.BodyStructureDisposition{
				Value:  "attachment",
				Params: map[string]string{"filename": "work-order.pdf"},
			},
		},
	})
	return &imap.BodyStructureMultiPart{
		Subtype: "related",
		Extended: &imap.BodyStructureMultiPartExt{
			Params: map[string]string{"boundary": "REL"},
		},
		Children: children,
	}
}

func sampleRelatedMessage(imageCount int, imageMarker string) []byte {
	var b strings.Builder
	b.WriteString("From: a@example.com\r\n")
	b.WriteString("To: b@example.com\r\n")
	b.WriteString("Subject: Re: Units needing Serviced\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/related; boundary=\"REL\"\r\n")
	b.WriteString("\r\n")
	b.WriteString("--REL\r\n")
	b.WriteString("Content-Type: multipart/alternative; boundary=\"ALT\"\r\n")
	b.WriteString("\r\n")
	b.WriteString("--ALT\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Please service units 12 and 18.\r\n")
	b.WriteString("--ALT\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("<p>Please service units 12 and 18.</p>\r\n")
	b.WriteString("--ALT--\r\n")
	payload := base64.StdEncoding.EncodeToString([]byte(imageMarker))
	for i := 0; i < imageCount; i++ {
		b.WriteString("--REL\r\n")
		b.WriteString(fmt.Sprintf("Content-Type: image/png; name=\"img%d.png\"\r\n", i))
		b.WriteString("Content-Transfer-Encoding: base64\r\n")
		b.WriteString(fmt.Sprintf("Content-ID: <img%d@cid>\r\n", i))
		b.WriteString(fmt.Sprintf("Content-Disposition: inline; filename=\"img%d.png\"\r\n", i))
		b.WriteString("\r\n")
		b.WriteString(payload)
		b.WriteString("\r\n")
	}
	b.WriteString("--REL\r\n")
	b.WriteString("Content-Type: application/pdf; name=\"work-order.pdf\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"work-order.pdf\"\r\n")
	b.WriteString("\r\n")
	b.WriteString(base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 fake")))
	b.WriteString("\r\n")
	b.WriteString("--REL--\r\n")
	return []byte(b.String())
}

func startLiteFetchServer(t *testing.T, raw []byte) (*Client, func()) {
	t.Helper()

	mem := imapmemserver.New()
	user := imapmemserver.NewUser("user", "pass")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatalf("Create INBOX: %v", err)
	}
	mem.AddUser(user)

	server := imapserver.New(&imapserver.Options{
		NewSession: func(conn *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		InsecureAuth: true,
		Caps: imap.CapSet{
			imap.CapIMAP4rev1: {},
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go server.Serve(ln)

	imapClient, err := imapclient.DialInsecure(ln.Addr().String(), nil)
	if err != nil {
		t.Fatalf("DialInsecure: %v", err)
	}
	if err := imapClient.Login("user", "pass").Wait(); err != nil {
		t.Fatalf("Login: %v", err)
	}

	appendCmd := imapClient.Append("INBOX", int64(len(raw)), nil)
	if _, err := appendCmd.Write(raw); err != nil {
		t.Fatalf("Append write: %v", err)
	}
	if err := appendCmd.Close(); err != nil {
		t.Fatalf("Append close: %v", err)
	}
	if _, err := appendCmd.Wait(); err != nil {
		t.Fatalf("Append wait: %v", err)
	}

	c := &Client{imap: imapClient}
	if _, err := c.SelectMailbox("INBOX"); err != nil {
		t.Fatalf("Select: %v", err)
	}

	return c, func() {
		imapClient.Close()
		server.Close()
		ln.Close()
	}
}
