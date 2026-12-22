package mail

import (
	"fmt"
	stdhtml "html"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yjwong/lark-cli/internal/config"
)

// InlineImage is an image embedded in the HTML body and referenced as cid:<CID>.
type InlineImage struct {
	CID         string
	Path        string // read from disk when Data is nil
	Data        []byte // in-memory image (e.g. re-attached from a quoted message)
	ContentType string // used with Data; Path images derive it from the extension
}

// Signature is the user's outgoing email signature, loaded from the config dir:
//
//	signature.html        HTML signature (may reference images as cid:<file name>)
//	signature.txt         plain-text signature for the text/plain alternative
//	signature-assets/     images referenced from signature.html
type Signature struct {
	HTML   string
	Text   string
	Images []InlineImage
}

var cidRe = regexp.MustCompile(`cid:([A-Za-z0-9._-]+)`)

// SignatureDir returns the directory holding the signature files.
func SignatureDir() string {
	return config.GetConfigDir()
}

// LoadSignature reads the signature from the config dir. It returns nil, nil
// when no signature.html exists.
func LoadSignature() (*Signature, error) {
	dir := SignatureDir()
	htmlBytes, err := os.ReadFile(filepath.Join(dir, "signature.html"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading signature.html: %w", err)
	}
	sig := &Signature{HTML: string(htmlBytes)}

	if txt, err := os.ReadFile(filepath.Join(dir, "signature.txt")); err == nil {
		sig.Text = strings.TrimSpace(string(txt))
	} else {
		sig.Text = extractTextBody([]byte("Content-Type: text/html\r\n\r\n" + sig.HTML))
	}

	seen := map[string]bool{}
	for _, m := range cidRe.FindAllStringSubmatch(sig.HTML, -1) {
		cid := m[1]
		if seen[cid] {
			continue
		}
		seen[cid] = true
		p := filepath.Join(dir, "signature-assets", cid)
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("signature image %s not found in %s", cid, filepath.Dir(p))
		}
		sig.Images = append(sig.Images, InlineImage{CID: cid, Path: p})
	}
	return sig, nil
}

const htmlBodyStyle = `font-family:Arial,Helvetica,sans-serif;font-size:14px;color:#222222;line-height:1.5`

// textToHTML escapes plain text and keeps its line breaks.
func textToHTML(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(stdhtml.EscapeString(text), "\n", "<br>\n")
}

// Apply sets opts.Body and opts.HTMLBody to text + signature (+ quoted original,
// if any) and adds the signature's inline images. An HTML body already set on
// opts (e.g. from --html-file) gets the signature appended instead of being
// generated from text. quotedHTML, when set, is used as the HTML quote
// instead of the plain-text quote (see QuoteOriginalHTML). A nil Signature
// builds the same body without a signature.
func (s *Signature) Apply(opts *SendOptions, text, quoted, quotedHTML string) {
	if s == nil {
		s = &Signature{}
	}
	plain := strings.TrimRight(text, "\r\n ")
	if s.Text != "" {
		plain += "\n\n" + s.Text
	}
	if quoted != "" {
		plain += "\n\n" + quoted
	}
	opts.Body = plain

	if opts.HTMLBody != "" {
		h := opts.HTMLBody
		if i := strings.LastIndex(strings.ToLower(h), "</body>"); i >= 0 {
			opts.HTMLBody = h[:i] + s.HTML + h[i:]
		} else {
			opts.HTMLBody = h + s.HTML
		}
	} else {
		var b strings.Builder
		b.WriteString(`<div style="` + htmlBodyStyle + `">`)
		b.WriteString(textToHTML(strings.TrimRight(text, "\r\n ")))
		b.WriteString("\n")
		b.WriteString(s.HTML)
		if quotedHTML != "" {
			b.WriteString("</div>\n")
			b.WriteString(quotedHTML)
			opts.HTMLBody = b.String()
			opts.InlineImages = append(opts.InlineImages, s.Images...)
			return
		}
		if quoted != "" {
			b.WriteString(`<br><div style="color:#555555;border-left:2px solid #cccccc;padding-left:10px;margin-top:12px">`)
			b.WriteString(textToHTML(quoted))
			b.WriteString("</div>")
		}
		b.WriteString("</div>")
		opts.HTMLBody = b.String()
	}
	opts.InlineImages = append(opts.InlineImages, s.Images...)
}

func inlineImageType(path string) string {
	t := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if t == "" {
		t = "application/octet-stream"
	}
	return t
}
