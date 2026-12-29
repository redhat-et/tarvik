package svid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recorder is a server that remembers the token of each request.
func recorder(t *testing.T, tokens *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		*tokens = append(*tokens, r.Header.Get(Header))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func client(t *testing.T, s *Source, url string) *http.Client {
	t.Helper()
	c, err := s.Client(url)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func get(c *http.Client, url string) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func TestClient_AddsHeader(t *testing.T) {
	var got []string
	srv := recorder(t, &got)
	c := client(t, NewSource("aud", (&fakeSpire{}).fetch), srv.URL+"/mcp")
	if err := get(c, srv.URL+"/mcp"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "token-1" {
		t.Errorf("tokens at the server = %q, want token-1", got)
	}
}

func TestClient_NoRedirectToOtherHost(t *testing.T) {
	var got []string
	other := recorder(t, &got)
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	c := client(t, NewSource("aud", (&fakeSpire{}).fetch), srv.URL)
	if err := get(c, srv.URL); err == nil {
		t.Error("want an error for a redirect")
	}
	if len(got) != 0 {
		t.Errorf("the other server got %d requests", len(got))
	}
}

func TestClient_OtherHostRefused(t *testing.T) {
	var got []string
	other := recorder(t, &got)
	c := client(t, NewSource("aud", (&fakeSpire{}).fetch), "http://mcp.example/mcp")
	if err := get(c, other.URL); err == nil {
		t.Error("want an error for another host")
	}
	if len(got) != 0 {
		t.Errorf("the other server got %d requests", len(got))
	}
}

func TestClient_NoRedirectOnSameHost(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if err := get(client(t, NewSource("aud", (&fakeSpire{}).fetch), srv.URL), srv.URL); err == nil {
		t.Error("want an error for a redirect")
	}
	if requests != 1 {
		t.Errorf("%d requests, want 1", requests)
	}
}

func TestClient_OtherSchemeRefused(t *testing.T) {
	var got []string
	srv := recorder(t, &got) // plain HTTP
	c := client(t, NewSource("aud", (&fakeSpire{}).fetch), strings.Replace(srv.URL, "http:", "https:", 1))
	if err := get(c, srv.URL); err == nil || len(got) != 0 {
		t.Errorf("error = %v, %d requests, want an error and no request", err, len(got))
	}
}

// An HTTP proxy could read the token of a plain HTTP request. For HTTPS, it
// sees only the host.
func TestClient_NoProxyForPlainHTTP(t *testing.T) {
	for url, want := range map[string]bool{"http://praxis:8090/mcp": false, "https://praxis:8443/mcp": true} {
		c := client(t, NewSource("aud", (&fakeSpire{}).fetch), url)
		next := c.Transport.(*transport).next.(*http.Transport)
		if got := next.Proxy != nil; got != want {
			t.Errorf("%s: uses a proxy = %v, want %v", url, got, want)
		}
	}
}

func TestClient_CallerRequestUnchanged(t *testing.T) {
	var got []string
	srv := recorder(t, &got)
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client(t, NewSource("aud", (&fakeSpire{}).fetch), srv.URL).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if req.Header.Get(Header) != "" {
		t.Error("the token is in the caller's request")
	}
}

func TestClient_NewTokenAfterRenewal(t *testing.T) {
	var got []string
	srv := recorder(t, &got)
	s := NewSource("aud", (&fakeSpire{}).fetch)
	c := client(t, s, srv.URL)
	if err := get(c, srv.URL); err != nil {
		t.Fatal(err)
	}
	s.expiry = time.Now() // a real server and a fake clock don't go together
	if err := get(c, srv.URL); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1] != "token-2" {
		t.Errorf("tokens at the server = %q, want token-1 and token-2", got)
	}
}

func TestClient_ErrorWithoutToken(t *testing.T) {
	var got []string
	srv := recorder(t, &got)
	s := NewSource("aud", func(context.Context, string) (string, time.Time, error) {
		return "", time.Time{}, errors.New("no identity issued")
	})
	if err := get(client(t, s, srv.URL), srv.URL); err == nil {
		t.Error("want an error")
	}
	if len(got) != 0 {
		t.Errorf("the server got %d requests without a token", len(got))
	}
}
