package mail

import (
	"testing"
)

func TestParseMessageListsAttachmentsAndSkipsInlineImages(t *testing.T) {
	raw := []byte("" +
		"To: Bob <bob@example.com>\r\n" +
		"Cc: Carol <carol@example.com>\r\n" +
		"Content-Type: multipart/mixed; boundary=\"MIX\"\r\n" +
		"\r\n" +
		"--MIX\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"See attached.\r\n" +
		"--MIX\r\n" +
		"Content-Type: image/png; name=\"logo.png\"\r\n" +
		"Content-Disposition: inline; filename=\"logo.png\"\r\n" +
		"Content-ID: <logo@cid>\r\n" +
		"\r\n" +
		"--MIX\r\n" +
		"Content-Type: application/pdf; name=\"report.pdf\"\r\n" +
		"Content-Disposition: attachment; filename=\"report.pdf\"\r\n" +
		"\r\n" +
		"--MIX--\r\n")

	parsed := ParseMessage(raw)
	if parsed.Text != "See attached." {
		t.Fatalf("text = %q", parsed.Text)
	}
	if parsed.To != "Bob <bob@example.com>" {
		t.Fatalf("to = %q", parsed.To)
	}
	if parsed.Cc != "Carol <carol@example.com>" {
		t.Fatalf("cc = %q", parsed.Cc)
	}
	if len(parsed.Attachments) != 1 || parsed.Attachments[0] != "report.pdf" {
		t.Fatalf("attachments = %#v, want [report.pdf]", parsed.Attachments)
	}
}
