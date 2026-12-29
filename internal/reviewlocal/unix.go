package reviewlocal

import (
	"context"
	"net"
	"net/http"
)

// UnixHTTP returns an http.Client that dials the unix socket at path and nothing else. The URL host is ignored, so callers pass any host such as http://engine.
func UnixHTTP(path string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}
}
