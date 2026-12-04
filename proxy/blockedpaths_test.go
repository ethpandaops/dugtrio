package proxy

import (
	"net/url"
	"testing"

	"github.com/ethpandaops/dugtrio/types"
)

func TestCheckBlockedPaths(t *testing.T) {
	proxy, _ := newTestProxy(t, &types.ProxyConfig{BlockedPaths: []string{"^/(lighthouse|teku)/", "^/eth/v[0-9]+/lodestar/"}})

	tests := []struct {
		path    string
		blocked bool
	}{
		{"/teku/v1/admin/log_level", true},
		{"/%74eku/v1/admin/log_level", true},
		{"/lighthouse/add_peer", true},
		{"/%6Cighthouse/add_peer", true},
		{"/eth/v1/lodestar/write_heapdump", true},
		{"/eth/v1/%6Codestar/write_heapdump", true},
		{"/eth/v1/node/version", false},
		{"/eth/v1/beacon/headers/head", false},
	}

	for _, test := range tests {
		reqURL, err := url.Parse("http://localhost" + test.path)
		if err != nil {
			t.Fatalf("%v: %v", test.path, err)
		}

		if blocked := proxy.checkBlockedPaths(reqURL); blocked != test.blocked {
			t.Errorf("%v: blocked = %v, want %v", test.path, blocked, test.blocked)
		}
	}
}
