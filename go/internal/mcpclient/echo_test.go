package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// A server may repeat what it was sent, in any wording. The probe knows the
// values it sent, so none of them may come back out of it.
func TestProbeNeverRepeatsAConfiguredSecret(t *testing.T) {
	const secret = "plainvalue99"
	answers := map[string]http.HandlerFunc{
		"error body": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, "unknown client %s", secret)
		},
		"not json-rpc": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, "hello %s", secret)
		},
		"json-rpc error": func(w http.ResponseWriter, r *http.Request) {
			var req rpcRequest
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &req)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32000,"message":"no user %s"}}`, req.ID, secret)
		},
		"server name": func(w http.ResponseWriter, r *http.Request) {
			var req rpcRequest
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &req)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"for %s","version":"%s"}}}`, req.ID, secret, secret)
		},
	}
	for name, answer := range answers {
		srv := httptest.NewServer(answer)
		for where, spec := range map[string]Spec{
			"header": {URL: srv.URL, Headers: map[string]string{"X-Team": secret}},
			"bearer": {URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer " + secret}},
			"query":  {URL: srv.URL + "/?team=" + secret},
			"user":   {URL: strings.Replace(srv.URL, "http://", "http://me:"+secret+"@", 1)},
		} {
			spec.Transport = "http"
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			res := Probe(ctx, spec)
			cancel()
			if all := fmt.Sprintf("%+v", res); strings.Contains(all, secret) {
				t.Errorf("%s, sent in the %s: %s", name, where, all)
			}
		}
		srv.Close()
	}
}

func TestStdioProbeNeverRepeatsAConfiguredSecret(t *testing.T) {
	if os.Getenv("SYNCA_ECHO_SERVER") != "" {
		var req rpcRequest
		_ = json.NewDecoder(os.Stdin).Decode(&req)
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%d,\"error\":{\"code\":1,\"message\":\"bad %s\"}}\n", req.ID, os.Getenv("TEAM"))
		os.Exit(0)
	}
	res := Probe(context.Background(), Spec{
		Transport: "stdio",
		Command:   []string{os.Args[0], "-test.run=TestStdioProbeNeverRepeatsAConfiguredSecret"},
		Env:       map[string]string{"SYNCA_ECHO_SERVER": "1", "TEAM": "plainvalue99"},
		Timeout:   10 * time.Second,
	})
	if res.OK || !strings.Contains(res.Err, "bad ") {
		t.Fatalf("the echo server did not answer: %+v", res)
	}
	if strings.Contains(res.Err, "plainvalue99") {
		t.Fatal(res.Err)
	}
}
