package mcpclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Probe errors are printed and cached in a file, which for a project lives in
// the repository.
func TestProbeErrorsHideURLSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	for _, transport := range []string{"http", "sse"} {
		for _, url := range []string{
			srv.URL + "/mcp?api_key=hunter2value&x=1",
			"http://127.0.0.1:1/mcp?token=hunter2value",
		} {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			res := Probe(ctx, Spec{Transport: transport, URL: url})
			cancel()
			if res.OK {
				t.Fatal("probe of a refusing server succeeded")
			}
			if strings.Contains(res.Err, "hunter2value") {
				t.Errorf("%s: %s", transport, res.Err)
			}
		}
	}
}

func TestProbeDoesNotSendHeadersElsewhere(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "" {
			leaked.Store(true)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer other.Close()

	t.Run("redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		}))
		defer srv.Close()
		probeOnce(t, "http", srv.URL)
	})
	t.Run("sse endpoint", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: endpoint\ndata: %s/messages\n\n", other.URL)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		defer srv.Close()
		probeOnce(t, "sse", srv.URL)
	})
	if leaked.Load() {
		t.Fatal("the header key reached another server")
	}
}

// A redirect from https to http on the same host would send the key in clear.
func TestProbeRefusesASchemeDowngrade(t *testing.T) {
	check := probeHTTPClient().CheckRedirect
	from, _ := http.NewRequest(http.MethodGet, "https://mcp.example.com/a", nil)
	to, _ := http.NewRequest(http.MethodGet, "http://mcp.example.com/a", nil)
	if check(to, []*http.Request{from}) == nil {
		t.Fatal("https to http was followed")
	}
	if err := check(from, []*http.Request{to}); err != nil {
		t.Fatalf("http to https was refused: %v", err)
	}
}

func probeOnce(t *testing.T, transport, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if Probe(ctx, Spec{Transport: transport, URL: url, Headers: map[string]string{"X-API-Key": "k"}}).OK {
		t.Fatal("probe succeeded")
	}
}
