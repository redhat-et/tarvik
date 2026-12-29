package svid

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/redhat-et/tarvik/internal/egress"
)

// Header carries the token. Praxis reads the workload identity from it.
const Header = "X-Workload-Token"

// Client returns an egress client that sends the token with each request to
// the scheme and host of serverURL. It refuses other hosts and redirects, so
// the token can't leave for another server. Plain HTTP doesn't use a proxy.
func (s *Source) Client(serverURL string) (*http.Client, error) {
	u, err := url.Parse(serverURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("the server URL must be absolute")
	}
	c := egress.NewClient(0)
	next := egress.NewTransport()
	if u.Scheme != "https" {
		next.Proxy = nil // a proxy could read the token
	}
	c.Transport = &transport{source: s, next: next, scheme: u.Scheme, host: u.Host}
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not followed with a SPIFFE token")
	}
	return c, nil
}

type transport struct {
	source       *Source
	next         http.RoundTripper
	scheme, host string
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := "", fmt.Errorf("the SPIFFE token is only for %s://%s", t.scheme, t.host)
	if r.URL.Scheme == t.scheme && r.URL.Host == t.host {
		token, err = t.source.Token(r.Context())
	}
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close() // a RoundTripper must always close the body
		}
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set(Header, token)
	return t.next.RoundTrip(r)
}
