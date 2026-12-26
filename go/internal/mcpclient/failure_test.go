package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// rpcServer answers each method with whatever reply returns; a notification
// gets notifyStatus.
func rpcServer(t *testing.T, notifyStatus int, reply func(w http.ResponseWriter, method, cursor string, id uint64)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     *uint64 `json:"id"`
			Method string  `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		if r.Method != http.MethodPost {
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.ID == nil {
			w.WriteHeader(notifyStatus)
			return
		}
		reply(w, req.Method, req.Params.Cursor, *req.ID)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func answer(w http.ResponseWriter, id uint64, result string) {
	writeRPC(w, false, &id, result, nil)
}

func probeURL(url string) Result {
	return Probe(context.Background(), Spec{Transport: "http", URL: url, Timeout: 5 * time.Second})
}

// Servers that answer badly are reported as such, and never as healthy.
func TestProbeReportsABrokenServer(t *testing.T) {
	ok := func(method string) string {
		if method == "initialize" {
			return initResult
		}
		return `{}`
	}
	cases := map[string]struct {
		notify int
		reply  func(w http.ResponseWriter, method, cursor string, id uint64)
		want   string
	}{
		"initialize is a list":     {202, func(w http.ResponseWriter, m, _ string, id uint64) { answer(w, id, `[1]`) }, "initialize result is not an object"},
		"initialize is mistyped":   {202, func(w http.ResponseWriter, m, _ string, id uint64) { answer(w, id, `{"serverInfo":7}`) }, "initialize result is unreadable"},
		"notification refused":     {403, func(w http.ResponseWriter, m, _ string, id uint64) { answer(w, id, ok(m)) }, "rejected the notification with 403"},
		"accepted without a reply": {202, func(w http.ResponseWriter, m, _ string, id uint64) { w.WriteHeader(http.StatusAccepted) }, "without a response"},
		"another request's reply":  {202, func(w http.ResponseWriter, m, _ string, id uint64) { answer(w, id+40, `{}`) }, "does not answer request"},
		"stream ends early": {202, func(w http.ResponseWriter, m, _ string, id uint64) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": hello\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"log\"}\n\n")
		}, "stream ended before the response"},
		"tools is not a list": {202, func(w http.ResponseWriter, m, _ string, id uint64) {
			if m == "initialize" {
				answer(w, id, initResult)
				return
			}
			answer(w, id, `{"tools":{}}`)
		}, "tools is not an array"},
		"tools result is a number": {202, func(w http.ResponseWriter, m, _ string, id uint64) {
			if m == "initialize" {
				answer(w, id, initResult)
				return
			}
			answer(w, id, `5`)
		}, "tools/list result is not an object"},
		"endless pages": {202, func(w http.ResponseWriter, m, cursor string, id uint64) {
			if m == "initialize" {
				answer(w, id, initResult)
				return
			}
			answer(w, id, `{"tools":[],"nextCursor":"again"}`)
		}, "did not finish within"},
		"redirect loop": {202, func(w http.ResponseWriter, m, _ string, id uint64) {
			w.Header().Set("Location", "/again")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, "too many redirects"},
		"server error": {202, func(w http.ResponseWriter, m, _ string, id uint64) { http.Error(w, "kaboom", 500) }, "answered 500: kaboom"},
	}
	for name, c := range cases {
		res := probeURL(rpcServer(t, c.notify, c.reply))
		if res.OK || !strings.Contains(res.Err, c.want) {
			t.Errorf("%s: ok=%v err=%q", name, res.OK, res.Err)
		}
	}
}

// Pages are followed to the end, and a failing optional list leaves the server
// healthy with the gap written down.
func TestProbeCountsEveryPageAndNotesAFailedList(t *testing.T) {
	url := rpcServer(t, 202, func(w http.ResponseWriter, method, cursor string, id uint64) {
		switch {
		case method == "initialize":
			answer(w, id, initResult)
		case method == "tools/list" && cursor == "":
			answer(w, id, `{"tools":[`+toolA+`],"nextCursor":"2"}`)
		case method == "tools/list":
			answer(w, id, `{"tools":[`+toolB+`]}`)
		default:
			writeRPC(w, false, &id, "", &rpcError{Code: -32000, Message: method + " is down"})
		}
	})
	res := probeURL(url)
	if !res.OK || res.Tools != 2 || res.Tokens != (len(toolA)+len(toolB))/4 {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{"resources: resources/list failed", "prompts: prompts/list failed", "-32000"} {
		if !strings.Contains(res.Err, want) {
			t.Errorf("missing %q in %q", want, res.Err)
		}
	}
}

// Only an old server gets the second, older protocol version.
func TestProbeRetriesWithTheOlderProtocol(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     *uint64 `json:"id"`
			Method string  `json:"method"`
			Params struct {
				Protocol string `json:"protocolVersion"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if req.Method == "initialize" {
			asked = append(asked, req.Params.Protocol)
			if req.Params.Protocol != protocolLegacy {
				writeRPC(w, false, req.ID, "", &rpcError{Code: -32602, Message: "unsupported version"})
				return
			}
			answer(w, *req.ID, `{"protocolVersion":"2024-11-05","capabilities":{}}`)
		}
	}))
	t.Cleanup(srv.Close)
	res := probeURL(srv.URL)
	if !res.OK || res.Protocol != protocolLegacy || strings.Join(asked, " ") != protocolNew+" "+protocolLegacy {
		t.Fatalf("%+v asked %v", res, asked)
	}
}

func TestProbeBadInput(t *testing.T) {
	for name, c := range map[string]struct {
		spec Spec
		want string
	}{
		"transport":       {Spec{Transport: "carrier-pigeon"}, "unsupported transport"},
		"http url":        {Spec{Transport: "http", URL: "ftp://x"}, "not an http(s) URL"},
		"sse url":         {Spec{Transport: "sse", URL: "nonsense"}, "not an http(s) URL"},
		"no command":      {Spec{Transport: "stdio"}, "no command"},
		"missing program": {Spec{Transport: "stdio", Command: []string{"/nonexistent/server"}}, "/nonexistent/server"},
	} {
		c.spec.Timeout = 3 * time.Second
		res := Probe(context.Background(), c.spec)
		if res.OK || res.Err == "" || !strings.Contains(res.Err, c.want) {
			t.Errorf("%s: ok=%v err=%q", name, res.OK, res.Err)
		}
	}
}

// A server that exits is reported at once, not after the whole timeout.
func TestProbeNoticesAServerThatExits(t *testing.T) {
	for name, script := range map[string]string{
		"silent":       "exit 1",
		"prints noise": "echo boom >&2; echo hello; exit 3",
		"reads first":  "read line; exit 0",
	} {
		started := time.Now()
		res := Probe(context.Background(), Spec{Transport: "stdio", Command: []string{"/bin/sh", "-c", script}, Timeout: 20 * time.Second})
		if res.OK || !strings.Contains(res.Err, "the server ") || time.Since(started) > 8*time.Second {
			t.Errorf("%s: ok=%v after %v err=%q", name, res.OK, time.Since(started), res.Err)
		}
	}
}

// A legacy SSE server that never says where to post, or hangs up before it
// answers, fails instead of hanging the probe.
func TestProbeSSEThatNeverAnswers(t *testing.T) {
	for name, stream := range map[string]struct {
		events string
		want   string
	}{
		// Without an endpoint synca tries the URL as streamable HTTP.
		"no endpoint": {": nothing\n\n", "answered 404"},
		"hangs up":    {"event: endpoint\ndata: /post\n\n", "closed"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, stream.events)
			case r.URL.Path == "/post":
				w.WriteHeader(http.StatusAccepted)
			default:
				http.NotFound(w, r)
			}
		}))
		started := time.Now()
		res := Probe(context.Background(), Spec{Transport: "sse", URL: srv.URL, Timeout: 20 * time.Second})
		srv.Close()
		if res.OK || !strings.Contains(res.Err, stream.want) || time.Since(started) > 8*time.Second {
			t.Errorf("%s: ok=%v after %v err=%q", name, res.OK, time.Since(started), res.Err)
		}
	}
}
