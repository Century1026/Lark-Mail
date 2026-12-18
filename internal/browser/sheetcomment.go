package browser

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const sheetObjType = "3" // Lark's web API object type for spreadsheets

var (
	cellRefRe    = regexp.MustCompile(`^([A-Za-z]{1,3})([1-9][0-9]{0,6})$`)
	mentionTagRe = regexp.MustCompile(`@\{([^{}]+)\}`)
)

// NormalizeCell validates a single A1-style cell reference and upper-cases it.
func NormalizeCell(cell string) (string, error) {
	m := cellRefRe.FindStringSubmatch(strings.TrimSpace(cell))
	if m == nil {
		return "", fmt.Errorf("%q is not a single cell like A1 (ranges are not supported)", cell)
	}
	return strings.ToUpper(m[1]) + m[2], nil
}

// MentionNames returns the distinct @{Name} mentions in text, in order.
func MentionNames(text string) []string {
	seen := map[string]bool{}
	var names []string
	for _, m := range mentionTagRe.FindAllStringSubmatch(text, -1) {
		n := strings.TrimSpace(m[1])
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	return names
}

// MentionUser is a person that can be @-mentioned in a comment.
type MentionUser struct {
	ID   string // numeric web user id used in the <at token="..."> tag
	Name string // display name shown after the @
}

// BuildCommentContent turns text with @{Name} mentions into the markup the web
// app sends. Other text is HTML-escaped. users maps each mention name to its user.
func BuildCommentContent(text string, users map[string]MentionUser) (string, error) {
	var b strings.Builder
	last := 0
	for _, loc := range mentionTagRe.FindAllStringSubmatchIndex(text, -1) {
		b.WriteString(html.EscapeString(text[last:loc[0]]))
		name := strings.TrimSpace(text[loc[2]:loc[3]])
		u, ok := users[name]
		if !ok {
			return "", fmt.Errorf("mention @{%s} was not resolved", name)
		}
		fmt.Fprintf(&b, `<at type="0" href="" token="%s">@%s</at>`, u.ID, html.EscapeString(u.Name))
		last = loc[1]
	}
	b.WriteString(html.EscapeString(text[last:]))
	return b.String(), nil
}

func newUUID() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// SheetCommentRequest describes a cell-anchored comment.
type SheetCommentRequest struct {
	SpreadsheetToken string
	SheetID          string
	Cell             string // normalized, e.g. "G1"
	CellText         string // current text of the cell, shown as the quote
	Content          string // markup from BuildCommentContent
	Notify           bool
}

// Form builds the request body the web app sends to /space/api/comment/add/.
// The anchor is the quote ("G1 <cell text>") plus the sheet id in notify_extra.
func (r SheetCommentRequest) Form() url.Values {
	extra, _ := json.Marshal(map[string]any{
		"image_list":       []any{},
		"image_extra_list": map[string]any{},
		"notify_extra":     map[string]string{"sheet": r.SheetID},
	})
	v := url.Values{}
	v.Set("obj_type", sheetObjType)
	v.Set("token", r.SpreadsheetToken)
	v.Set("biz_type", "0")
	v.Set("parent_type", "")
	v.Set("parent_token", "")
	v.Set("is_whole", "0")
	v.Set("quote", strings.TrimSpace(r.Cell+" "+r.CellText))
	v.Set("content", r.Content)
	v.Set("comment_uuid", newUUID())
	v.Set("reply_uuid", newUUID())
	v.Set("extra", string(extra))
	v.Set("comment_extra", `{"visibility":0}`)
	if r.Notify {
		v.Set("notify", "true")
	} else {
		v.Set("notify", "false")
	}
	return v
}

type webEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func decodeEnvelope(resp *WebResponse) (json.RawMessage, error) {
	if resp.Status != 200 {
		return nil, fmt.Errorf("HTTP %d from Lark web API", resp.Status)
	}
	var env webEnvelope
	if err := json.Unmarshal([]byte(resp.Body), &env); err != nil {
		return nil, fmt.Errorf("unexpected Lark web API reply: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("Lark web API error %d: %s", env.Code, env.Msg)
	}
	return env.Data, nil
}

// CellIndex converts a normalized cell like "G1" to zero-based (row, col).
func CellIndex(cell string) (row, col int, err error) {
	m := cellRefRe.FindStringSubmatch(cell)
	if m == nil {
		return 0, 0, fmt.Errorf("%q is not a single cell", cell)
	}
	for _, r := range strings.ToUpper(m[1]) {
		col = col*26 + int(r-'A') + 1
	}
	n := 0
	fmt.Sscanf(m[2], "%d", &n)
	return n - 1, col - 1, nil
}

func pbVarint(n int) []byte {
	var out []byte
	u := uint64(n)
	for {
		b := byte(u & 0x7f)
		u >>= 7
		if u == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func pbBytes(field int, data []byte) []byte {
	out := []byte{byte(field<<3 | 2)}
	out = append(out, pbVarint(len(data))...)
	return append(out, data...)
}

// bindOp builds the sheet operation that attaches a comment thread to a cell:
// op type 29, the sheet id, the (row, col) position and the comment id.
// This is the second half of what the web app does after comment/add; without
// it the thread exists but no cell shows it.
func bindOp(sheetID string, row, col int, commentID string) []byte {
	pos := append([]byte{0x08}, pbVarint(row)...)
	pos = append(pos, 0x18)
	pos = append(pos, pbVarint(col)...)
	payload, _ := json.Marshal(map[string]any{"comments": []map[string]string{{"id": commentID}}})
	inner := []byte{0x08, 0x1d}
	inner = append(inner, pbBytes(2, []byte(sheetID))...)
	inner = append(inner, pbBytes(4, pos)...)
	inner = append(inner, pbBytes(5, payload)...)
	return pbBytes(1, inner)
}

func gzipBase64(b []byte) string {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func randomMemberID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	n := uint64(0)
	for _, x := range b {
		n = n<<8 | uint64(x)
	}
	return fmt.Sprintf("%d", 10_000_000_000_000+n%90_000_000_000_000)
}

// BindSheetComment attaches an existing comment thread to a cell. revision
// returns the spreadsheet's current revision; it is called again on each retry
// because another editor may have committed in between.
func (s *WebSession) BindSheetComment(r SheetCommentRequest, commentID string, revision func() (int, error)) error {
	row, col, err := CellIndex(r.Cell)
	if err != nil {
		return err
	}
	content := gzipBase64(bindOp(r.SheetID, row, col, commentID))
	member := randomMemberID()
	var last string
	for attempt := 0; attempt < 4; attempt++ {
		rev, err := revision()
		if err != nil {
			return err
		}
		body, _ := json.Marshal(map[string]any{
			"base_rev": rev, "content": content, "mode": 0,
			"msg_timestamp": time.Now().UnixMilli(), "msg_id": newUUID(), "retryCount": attempt,
		})
		path := "/space/api/v2/sheet/user_changes?token=" + url.QueryEscape(r.SpreadsheetToken) + "&member_id=" + member
		resp, err := s.doJSON("POST", path, string(body))
		if err != nil {
			return err
		}
		data, err := decodeEnvelope(resp)
		if err != nil {
			return err
		}
		var d struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(data, &d)
		if d.Type == "ACCEPT_COMMIT" {
			return nil
		}
		last = d.Type
		time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
	}
	return fmt.Errorf("sheet did not accept the cell binding (last reply %q)", last)
}

// AddSheetComment posts a cell-anchored comment, binds it to its cell, and
// returns the comment id. If binding fails the thread already exists but is not
// shown on any cell; the error says so and carries the comment id.
func (s *WebSession) AddSheetComment(r SheetCommentRequest, revision func() (int, error)) (string, error) {
	resp, err := s.Do("POST", "/space/api/comment/add/", r.Form())
	if err != nil {
		return "", err
	}
	data, err := decodeEnvelope(resp)
	if err != nil {
		return "", err
	}
	var d struct {
		CommentID string `json:"comment_id"`
	}
	if err := json.Unmarshal(data, &d); err != nil || d.CommentID == "" {
		return "", fmt.Errorf("comment was not confirmed by Lark: %s", resp.Body)
	}
	if err := s.BindSheetComment(r, d.CommentID, revision); err != nil {
		return d.CommentID, fmt.Errorf("comment %s was created but is not attached to %s: %w", d.CommentID, r.Cell, err)
	}
	return d.CommentID, nil
}

type mentionEntity struct {
	Name         string `json:"name"`
	EnName       string `json:"en_name"`
	I18nUserName struct {
		EnUS string `json:"en_us"`
	} `json:"i18n_user_name"`
}

func (e mentionEntity) matches(name string) bool {
	for _, c := range []string{e.Name, e.EnName, e.I18nUserName.EnUS} {
		if c != "" && strings.EqualFold(strings.TrimSpace(c), name) {
			return true
		}
	}
	return false
}

// display is the name the web app shows after the @ (the English name when set).
func (e mentionEntity) display() string {
	if e.I18nUserName.EnUS != "" {
		return e.I18nUserName.EnUS
	}
	if e.EnName != "" {
		return e.EnName
	}
	return e.Name
}

// ResolveMention finds the one person called name, using the same search the
// web app's @ picker uses. It fails on no match or on more than one.
func (s *WebSession) ResolveMention(spreadsheetToken, name string) (MentionUser, error) {
	form := url.Values{}
	form.Set("config_source", "0")
	form.Set("obj_type", sheetObjType)
	form.Set("source", "3")
	form.Set("token", spreadsheetToken)
	form.Set("type", "0") // people only
	form.Set("user_type", "0")
	form.Set("content", name)
	resp, err := s.Do("POST", "/space/api/mention/recommend.v2", form)
	if err != nil {
		return MentionUser{}, err
	}
	data, err := decodeEnvelope(resp)
	if err != nil {
		return MentionUser{}, err
	}
	var d struct {
		Entities struct {
			Users map[string]mentionEntity `json:"users"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return MentionUser{}, err
	}
	var hits []MentionUser
	var seen []string
	for id, e := range d.Entities.Users {
		seen = append(seen, e.display())
		if e.matches(name) {
			hits = append(hits, MentionUser{ID: id, Name: e.display()})
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return MentionUser{}, fmt.Errorf("no person named exactly %q (search returned: %s)", name, strings.Join(seen, ", "))
	default:
		return MentionUser{}, fmt.Errorf("%q matches %d people; use the full display name", name, len(hits))
	}
}

// SheetComment is one comment thread as listed by ListSheetComments.
type SheetComment struct {
	CommentID string         `json:"comment_id"`
	Sheet     string         `json:"sheet,omitempty"`
	Quote     string         `json:"quote"`
	IsWhole   bool           `json:"is_whole"`
	Solved    bool           `json:"solved"`
	Replies   []CommentReply `json:"replies"`
}

// CommentReply is one message in a comment thread.
type CommentReply struct {
	Author  string `json:"author"`
	Content string `json:"content"`
	Time    string `json:"time"`
}

// ListSheetComments lists comment threads on a spreadsheet, optionally limited to one sheet tab.
func (s *WebSession) ListSheetComments(spreadsheetToken, sheetID string) ([]SheetComment, error) {
	q := url.Values{}
	q.Set("obj_type", sheetObjType)
	q.Set("token", spreadsheetToken)
	q.Add("comment_type_list", "0")
	q.Add("comment_type_list", "1")
	q.Set("need_comment_relations", "false")
	resp, err := s.Do("POST", "/space/api/comment/commentid/all?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	data, err := decodeEnvelope(resp)
	if err != nil {
		return nil, err
	}
	var ids struct {
		Part   []string `json:"partCommentIDs"`
		Whole  []string `json:"wholeCommentIDs"`
		Finish []string `json:"finishCommentIDs"`
	}
	if err := json.Unmarshal(data, &ids); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []SheetComment
	for _, group := range [][]string{ids.Part, ids.Whole, ids.Finish} {
		for _, id := range group {
			if seen[id] {
				continue
			}
			seen[id] = true
			form := url.Values{}
			form.Set("obj_type", sheetObjType)
			form.Set("token", spreadsheetToken)
			form.Set("comment_id", id)
			r, err := s.Do("POST", "/space/api/comment/get/", form)
			if err != nil {
				return nil, err
			}
			d, err := decodeEnvelope(r)
			if err != nil {
				return nil, err
			}
			threads, err := parseCommentThreads(d, sheetID)
			if err != nil {
				return nil, err
			}
			out = append(out, threads...)
		}
	}
	return out, nil
}

// parseCommentThreads reads a comment/get reply: a map of comment id to thread
// (plus an "entities" key that is skipped).
func parseCommentThreads(data json.RawMessage, sheetID string) ([]SheetComment, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	var out []SheetComment
	for id, raw := range m {
		if id == "entities" {
			continue
		}
		var c struct {
			CommentID   string `json:"comment_id"`
			Quote       string `json:"quote"`
			IsWhole     int    `json:"is_whole"`
			Finish      int    `json:"finish"`
			CommentList []struct {
				Content    string `json:"content"`
				Name       string `json:"name"`
				CreateTime string `json:"create_time"`
				Extra      struct {
					NotifyExtra struct {
						Sheet string `json:"sheet"`
					} `json:"notify_extra"`
				} `json:"extra"`
			} `json:"comment_list"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			continue
		}
		sc := SheetComment{CommentID: c.CommentID, Quote: c.Quote, IsWhole: c.IsWhole != 0, Solved: c.Finish != 0}
		for _, r := range c.CommentList {
			if sc.Sheet == "" {
				sc.Sheet = r.Extra.NotifyExtra.Sheet
			}
			sc.Replies = append(sc.Replies, CommentReply{Author: r.Name, Content: r.Content, Time: r.CreateTime})
		}
		if sheetID != "" && sc.Sheet != sheetID {
			continue
		}
		out = append(out, sc)
	}
	return out, nil
}
