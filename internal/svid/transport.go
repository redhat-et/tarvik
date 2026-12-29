package svid

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Header carries the token. Praxis reads the workload identity from it.
const Header = "X-Workload-Token"

// Client returns a copy of base that sends the token with each request to the
// scheme and host of serverURL. It refuses other hosts and redirects, so the
// token can't leave for another server.
func (s *Source) Client(base *http.Client, serverURL string) (*http.Client, error) {
	u, err := url.Parse(serverURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("the server URL must be absolute")
	}
	c := *base
	next := base.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = &transport{source: s, next: next, scheme: u.Scheme, host: u.Host}
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not followed with a SPIFFE token")
	}
	return &c, nil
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
