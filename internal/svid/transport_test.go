package svid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	c, err := s.Client(&http.Client{}, url)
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

func TestClient_NewTokenAfterRenewal(t *testing.T) {
	var got []string
	srv := recorder(t, &got)
	s := NewSource("aud", (&fakeSpire{}).fetch)
	c := client(t, s, srv.URL)
	if err := get(c, srv.URL); err != nil {
		t.Fatal(err)
	}
	s.renewAt = time.Now() // a real server and a fake clock don't go together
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

func TestClient_KeepsBaseClient(t *testing.T) {
	base := &http.Client{Timeout: time.Second}
	c := client(t, NewSource("aud", (&fakeSpire{}).fetch), "http://mcp.example")
	if c == base || base.Transport != nil || base.CheckRedirect != nil {
		t.Error("the base client was changed")
	}
}
