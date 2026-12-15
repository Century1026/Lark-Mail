package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestNormalizeCell(t *testing.T) {
	for in, want := range map[string]string{"g1": "G1", " H12 ": "H12", "AA100": "AA100"} {
		got, err := NormalizeCell(in)
		if err != nil || got != want {
			t.Errorf("NormalizeCell(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "G", "1G", "G1:H2", "G0", "ABCD1"} {
		if _, err := NormalizeCell(bad); err == nil {
			t.Errorf("NormalizeCell(%q) should fail", bad)
		}
	}
}

func TestMentionNamesDistinctInOrder(t *testing.T) {
	got := MentionNames("hi @{Abdul Mateen} and @{Kamran}, again @{Abdul Mateen}")
	if len(got) != 2 || got[0] != "Abdul Mateen" || got[1] != "Kamran" {
		t.Fatalf("got %v", got)
	}
}

func TestBuildCommentContent(t *testing.T) {
	users := map[string]MentionUser{"Abdul Mateen": {ID: "123", Name: "Abdul Mateen"}}
	got, err := BuildCommentContent("@{Abdul Mateen} a < b & c", users)
	if err != nil {
		t.Fatal(err)
	}
	want := `<at type="0" href="" token="123">@Abdul Mateen</at> a &lt; b &amp; c`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, err := BuildCommentContent("@{Nobody}", users); err == nil {
		t.Fatal("unresolved mention should fail")
	}
}

func TestFormCarriesTheAnchor(t *testing.T) {
	f := SheetCommentRequest{SpreadsheetToken: "TOK", SheetID: "qY2J6z", Cell: "G1", CellText: "Min floor (days)", Content: "x", Notify: true}.Form()
	if f.Get("quote") != "G1 Min floor (days)" || f.Get("is_whole") != "0" || f.Get("obj_type") != "3" || f.Get("notify") != "true" {
		t.Fatalf("bad form: %v", f)
	}
	var extra struct {
		Notify struct{ Sheet string } `json:"notify_extra"`
	}
	if err := json.Unmarshal([]byte(f.Get("extra")), &extra); err != nil || extra.Notify.Sheet != "qY2J6z" {
		t.Fatalf("extra = %s (%v)", f.Get("extra"), err)
	}
	if f.Get("comment_uuid") == "" || f.Get("comment_uuid") == f.Get("reply_uuid") {
		t.Fatal("uuids missing or equal")
	}
}

func TestPickTarget(t *testing.T) {
	ts := []cdpTarget{
		{ID: "a", Type: "page", URL: "https://open.larksuite.com/app/x", WebSocketDebuggerURL: "ws://a"},
		{ID: "b", Type: "page", URL: "https://glints.sg.larksuite.com/next/messenger/", WebSocketDebuggerURL: "ws://b"},
		{ID: "c", Type: "page", URL: "https://glints.sg.larksuite.com/sheets/TOK1?sheet=x", WebSocketDebuggerURL: "ws://c"},
		{ID: "d", Type: "service_worker", URL: "https://glints.sg.larksuite.com/sw.js", WebSocketDebuggerURL: "ws://d"},
	}
	if got := pickTarget(ts, "TOK1"); got == nil || got.ID != "c" {
		t.Fatalf("want sheet tab c, got %+v", got)
	}
	if got := pickTarget(ts, "OTHER"); got == nil || got.ID != "b" {
		t.Fatalf("want fallback b, got %+v", got)
	}
	if got := pickTarget(ts[:1], ""); got != nil {
		t.Fatalf("open.larksuite.com must not be used, got %+v", got)
	}
}

func TestParseCommentThreads(t *testing.T) {
	data := `{"1":{"comment_id":"1","quote":"G1 Min floor","is_whole":0,"finish":0,"comment_list":[{"content":"hi","name":"A","create_time":"t","extra":{"notify_extra":{"sheet":"s1"}}}]},"entities":{"users":{}}}`
	got, err := parseCommentThreads(json.RawMessage(data), "s1")
	if err != nil || len(got) != 1 || got[0].Quote != "G1 Min floor" || got[0].Sheet != "s1" || got[0].Replies[0].Content != "hi" {
		t.Fatalf("got %+v %v", got, err)
	}
	if got, _ := parseCommentThreads(json.RawMessage(data), "other"); len(got) != 0 {
		t.Fatal("sheet filter ignored")
	}
	if !strings.Contains(newUUID(), "-") {
		t.Fatal("uuid format")
	}
}

func TestBindOpMatchesWhatTheWebAppSends(t *testing.T) {
	// Captured from the Lark web app binding comment 7719468475575455505 to A1 on sheet 450746.
	want := "0a3d081d12063435303734362204080018002a2b7b22636f6d6d656e7473223a5b7b226964223a2237373139343638343735353735343535353035227d5d7d"
	if got := fmt.Sprintf("%x", bindOp("450746", 0, 0, "7719468475575455505")); got != want {
		t.Fatalf("A1 op\n got %s\nwant %s", got, want)
	}
	// B1 differs only in the column byte.
	wantB1 := "0a3d081d12063435303734362204080018012a2b7b22636f6d6d656e7473223a5b7b226964223a2237373139343638383736343839363431373435227d5d7d"
	if got := fmt.Sprintf("%x", bindOp("450746", 0, 1, "7719468876489641745")); got != wantB1 {
		t.Fatalf("B1 op\n got %s\nwant %s", got, wantB1)
	}
}

func TestCellIndex(t *testing.T) {
	for cell, want := range map[string][2]int{"A1": {0, 0}, "G1": {0, 6}, "Z9": {8, 25}, "AA1": {0, 26}, "H100": {99, 7}} {
		r, c, err := CellIndex(cell)
		if err != nil || r != want[0] || c != want[1] {
			t.Errorf("CellIndex(%s) = %d,%d,%v want %v", cell, r, c, err, want)
		}
	}
}
