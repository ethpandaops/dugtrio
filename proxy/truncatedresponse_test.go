package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/urfave/negroni"

	"github.com/ethpandaops/dugtrio/types"
)

// newTestFrontServer serves the proxy through the same middleware stack as the real server.
func newTestFrontServer(t *testing.T, proxy *BeaconProxy) *httptest.Server {
	t.Helper()

	router := mux.NewRouter()
	router.PathPrefix("/eth/").Handler(proxy)

	n := negroni.New()
	n.Use(negroni.NewRecovery())
	n.UseHandler(router)

	server := httptest.NewServer(n)
	t.Cleanup(server.Close)

	return server
}

// getFromTestEndpoint calls the proxy pinned to the given endpoint.
func getFromTestEndpoint(t *testing.T, server *httptest.Server, endpointName string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+testFailoverPath, http.NoBody)
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}

	req.Header.Set("X-Dugtrio-Next-Endpoint", endpointName)

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("unexpected request error: %v", err)
	}

	return resp
}

// truncatedHandler sends the given part of the body and then drops the connection.
func truncatedHandler(contentType, contentLength, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)

		if contentLength != "" {
			w.Header().Set("Content-Length", contentLength)
		}

		_, _ = w.Write([]byte(body))
		_ = http.NewResponseController(w).Flush()

		panic(http.ErrAbortHandler)
	}
}

// a response that breaks off upstream must break off for the client too, not end cleanly
func TestTruncatedResponseIsAborted(t *testing.T) {
	tests := []struct {
		name          string
		contentLength string
		body          string
	}{
		{name: "chunked", body: `{"data":[`},
		{name: "content length", contentLength: "100000", body: `{"data":[`},
		{name: "larger than the write buffers", body: strings.Repeat("a", 256*1024)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
			newTestEndpoint(t, beaconPool, "a", truncatedHandler("application/json", test.contentLength, test.body))

			resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("expected unexpected EOF, got %v (status %v, %v bytes)", err, resp.StatusCode, len(body))
			}

			if !strings.HasPrefix(test.body, string(body)) {
				t.Fatalf("client received data that the endpoint did not send (%v bytes)", len(body))
			}
		})
	}
}

// an endpoint switch cancels running calls, which cuts off a response that is still streaming
func TestCancelledResponseIsAborted(t *testing.T) {
	proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
	newTestEndpoint(t, beaconPool, "a", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 256*1024)))
		_ = http.NewResponseController(w).Flush()

		<-r.Context().Done()
	})

	resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")
	defer resp.Body.Close()

	for _, session := range proxy.GetAllSessions() {
		session.cancelActiveConnections()
	}

	if _, err := io.ReadAll(resp.Body); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected unexpected EOF, got %v", err)
	}
}

// complete responses still end cleanly
func TestCompleteResponseIsNotAborted(t *testing.T) {
	proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
	newTestEndpoint(t, beaconPool, "a", statusHandler(http.StatusOK, "a-ok"))

	resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")

	if body := readTestResponse(t, resp); body != "a-ok" || resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected response: %v %q", resp.StatusCode, body)
	}
}

// a call that fails before the response has started still gets a regular error response
func TestFailedCallReturnsInternalServerError(t *testing.T) {
	proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
	newTestEndpoint(t, beaconPool, "a", func(_ http.ResponseWriter, _ *http.Request) {
		panic(http.ErrAbortHandler)
	})

	resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")

	if body := readTestResponse(t, resp); body != "Internal Server Error" || resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("unexpected response: %v %q", resp.StatusCode, body)
	}
}

// event streams have no defined end, so they still end cleanly when the endpoint goes away
// or when an endpoint switch cancels them
func TestEventStreamEndsCleanly(t *testing.T) {
	const event = "event: head\ndata: {}\n\n"

	t.Run("endpoint closes", func(t *testing.T) {
		proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
		newTestEndpoint(t, beaconPool, "a", truncatedHandler("text/event-stream", "", event))

		resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")
		defer resp.Body.Close()

		if body := readTestResponse(t, resp); body != event {
			t.Fatalf("unexpected event stream: %q", body)
		}
	})

	t.Run("endpoint switch", func(t *testing.T) {
		proxy, beaconPool := newTestProxy(t, &types.ProxyConfig{CallTimeout: 5 * time.Second})
		newTestEndpoint(t, beaconPool, "a", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(event))
			_ = http.NewResponseController(w).Flush()

			<-r.Context().Done()
		})

		resp := getFromTestEndpoint(t, newTestFrontServer(t, proxy), "a")
		defer resp.Body.Close()

		received := make([]byte, len(event))
		if _, err := io.ReadFull(resp.Body, received); err != nil || string(received) != event {
			t.Fatalf("unexpected event stream start: %q, %v", received, err)
		}

		for _, session := range proxy.GetAllSessions() {
			session.cancelActiveConnections()
		}

		if _, err := io.ReadAll(resp.Body); err != nil {
			t.Fatalf("expected a clean end of the event stream, got %v", err)
		}
	})
}
