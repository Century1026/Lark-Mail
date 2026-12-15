package browser

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// WebSession runs same-origin requests to Lark's internal web API (/space/api/...)
// from inside a signed-in browser tab, reached over the Chrome DevTools Protocol.
//
// The public Open API cannot do some things the Lark web app can, for example
// anchor a comment to a spreadsheet cell. The web app's own endpoints
// authenticate with the browser's session cookie and a CSRF token, and the CLI
// deliberately does not read or export those. Instead it asks the tab itself to
// make the call, so the credentials never leave the browser.
type WebSession struct {
	ws      *websocket.Conn
	nextID  int
	Origin  string // e.g. https://glints.sg.larksuite.com
	TabURL  string
	timeout time.Duration
}

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func cdpHost() string {
	if v := strings.TrimSpace(os.Getenv("LARK_CDP_HOST")); v != "" {
		return v
	}
	return "127.0.0.1"
}

// cdpPorts returns the debug ports to try: LARK_CDP_PORT when set, otherwise
// 9222 (ThinkPad/Linux Chrome) then 9223 (Mac Dia).
func cdpPorts() []string {
	if v := strings.TrimSpace(os.Getenv("LARK_CDP_PORT")); v != "" {
		return []string{v}
	}
	return []string{"9222", "9223"}
}

// isLarkAppURL reports whether a tab URL is a signed-in Lark web app page that
// serves /space/api on its own origin (not the developer console or login).
func isLarkAppURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(h, ".larksuite.com") || strings.HasSuffix(h, ".feishu.cn") || strings.HasSuffix(h, ".larkoffice.com")) {
		return false
	}
	for _, p := range []string{"open.", "accounts.", "internal-api", "api"} {
		if strings.HasPrefix(h, p) {
			return false
		}
	}
	return true
}

// pickTarget chooses the best Lark tab: one already showing the spreadsheet,
// otherwise any Lark app tab.
func pickTarget(targets []cdpTarget, spreadsheetToken string) *cdpTarget {
	var fallback *cdpTarget
	for i := range targets {
		t := &targets[i]
		if t.Type != "page" || t.WebSocketDebuggerURL == "" || !isLarkAppURL(t.URL) {
			continue
		}
		if spreadsheetToken != "" && strings.Contains(t.URL, "/"+spreadsheetToken) {
			return t
		}
		if fallback == nil {
			fallback = t
		}
	}
	return fallback
}

// OpenWebSession connects to a signed-in Lark tab in a CDP-enabled browser.
func OpenWebSession(spreadsheetToken string) (*WebSession, error) {
	var lastErr error
	for _, port := range cdpPorts() {
		base := "http://" + cdpHost() + ":" + port
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get(base + "/json")
		if err != nil {
			lastErr = err
			continue
		}
		var targets []cdpTarget
		err = json.NewDecoder(resp.Body).Decode(&targets)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		t := pickTarget(targets, spreadsheetToken)
		if t == nil {
			lastErr = fmt.Errorf("browser on port %s has no signed-in Lark tab open", port)
			continue
		}
		conn, _, err := websocket.DefaultDialer.Dial(t.WebSocketDebuggerURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		u, _ := url.Parse(t.URL)
		return &WebSession{ws: conn, Origin: u.Scheme + "://" + u.Host, TabURL: t.URL, timeout: 30 * time.Second}, nil
	}
	return nil, fmt.Errorf("no CDP browser with a signed-in Lark tab (set LARK_CDP_PORT; tried %s): %v",
		strings.Join(cdpPorts(), ", "), lastErr)
}

// Close releases the DevTools connection.
func (s *WebSession) Close() { _ = s.ws.Close() }

type cdpEvalResult struct {
	ID     int `json:"id"`
	Result struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (s *WebSession) evalJSON(expr string) (json.RawMessage, error) {
	s.nextID++
	id := s.nextID
	msg := map[string]any{
		"id":     id,
		"method": "Runtime.evaluate",
		"params": map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true},
	}
	if err := s.ws.WriteJSON(msg); err != nil {
		return nil, err
	}
	_ = s.ws.SetReadDeadline(time.Now().Add(s.timeout))
	for {
		var r cdpEvalResult
		if err := s.ws.ReadJSON(&r); err != nil {
			return nil, err
		}
		if r.ID != id {
			continue // an event or an older reply
		}
		if r.Error != nil {
			return nil, fmt.Errorf("cdp: %s", r.Error.Message)
		}
		if ex := r.Result.ExceptionDetails; ex != nil {
			d := ex.Text
			if ex.Exception != nil && ex.Exception.Description != "" {
				d = ex.Exception.Description
			}
			return nil, fmt.Errorf("browser script failed: %s", d)
		}
		return r.Result.Result.Value, nil
	}
}

// WebResponse is the status and body of a request made by the tab.
type WebResponse struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// doJSON is like Do but sends a prebuilt JSON body.
func (s *WebSession) doJSON(method, path, jsonBody string) (*WebResponse, error) {
	return s.fetch(method, path, jsonBody, "application/json")
}

// Do makes a same-origin request from the tab. form (when non-nil) is sent as
// application/x-www-form-urlencoded, as the web app does.
func (s *WebSession) Do(method, path string, form url.Values) (*WebResponse, error) {
	if form == nil {
		return s.fetch(method, path, "", "")
	}
	return s.fetch(method, path, form.Encode(), "application/x-www-form-urlencoded")
}

func (s *WebSession) fetch(method, path, body, contentType string) (*WebResponse, error) {
	pathJS, _ := json.Marshal(path)
	methodJS, _ := json.Marshal(method)
	ctJS, _ := json.Marshal(contentType)
	bodyJS := "null"
	if contentType != "" {
		b, _ := json.Marshal(body)
		bodyJS = string(b)
	}
	expr := fmt.Sprintf(`(async () => {
  const csrf = ((document.cookie.match(/(?:^|; )_csrf_token=([^;]*)/) || [])[1]) || "";
  const body = %s;
  const headers = {
    "Accept": "application/json, text/plain, */*",
    "X-CSRFToken": csrf,
    "doc-biz": "Lark", "doc-platform": "web", "doc-os": "others",
    "x-lgw-terminal-type": "2", "x-lgw-app-id": "1664", "x-lsc-terminal": "web",
    "x-lsc-version": "1", "x-lsc-bizid": "2"
  };
  if (body !== null) headers["Content-Type"] = %s;
  const r = await fetch(%s, { method: %s, credentials: "include", headers, body });
  return { status: r.status, body: await r.text() };
})()`, bodyJS, string(ctJS), string(pathJS), string(methodJS))

	raw, err := s.evalJSON(expr)
	if err != nil {
		return nil, err
	}
	var out WebResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unexpected browser reply: %w", err)
	}
	return &out, nil
}
