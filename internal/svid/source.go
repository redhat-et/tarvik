// Package svid gets the agent's SPIFFE token (JWT-SVID) from SPIRE and sends
// it to the servers that need to know who the agent is.
package svid

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/spiffe/go-spiffe/v2/svid/jwtsvid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"
)

const (
	fetchTimeout = 5 * time.Second
	// retryDelay keeps a SPIRE outage from slowing down every call.
	retryDelay = 10 * time.Second
	// minLeft is the time that a token must still be valid to be used.
	minLeft = 10 * time.Second
)

// FetchFunc gets a new token for an audience.
type FetchFunc func(ctx context.Context, audience string) (token string, expiry time.Time, err error)

// Source keeps the token in memory and renews it after half of its lifetime.
// It is safe for concurrent use.
type Source struct {
	audience string
	fetch    FetchFunc

	// lock is a channel, because a cancelled caller must not wait for it.
	lock    chan struct{}
	token   string
	expiry  time.Time
	renewAt time.Time
}

// NewSource returns a source that gets its tokens from fetch.
func NewSource(audience string, fetch FetchFunc) *Source {
	return &Source{audience: audience, fetch: fetch, lock: make(chan struct{}, 1)}
}

// NewWorkloadSource returns a source that uses the SPIFFE Workload API. An
// empty socket means the environment variable SPIFFE_ENDPOINT_SOCKET.
func NewWorkloadSource(socket, audience string) *Source {
	var opts []workloadapi.ClientOption
	if socket != "" {
		opts = append(opts, workloadapi.WithAddr(socket))
	}
	return NewSource(audience, func(ctx context.Context, audience string) (string, time.Time, error) {
		// One connection per fetch: it happens only every few minutes.
		s, err := workloadapi.FetchJWTSVID(ctx, jwtsvid.Params{Audience: audience}, opts...)
		if err != nil {
			return "", time.Time{}, err
		}
		return s.Marshal(), s.Expiry, nil
	})
}

// Token returns a valid token. If SPIRE doesn't answer, it returns the old
// token as long as that is still valid.
func (s *Source) Token(ctx context.Context) (string, error) {
	select {
	case s.lock <- struct{}{}:
		defer func() { <-s.lock }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	usable := s.token != "" && time.Until(s.expiry) >= minLeft
	if usable && time.Now().Before(s.renewAt) {
		return s.token, nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	token, expiry, err := s.fetch(fetchCtx, s.audience)
	switch {
	case err == nil:
		s.token, s.expiry = token, expiry
		s.renewAt = time.Now().Add(time.Until(expiry) / 2)
		return token, nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case usable:
		s.renewAt = time.Now().Add(retryDelay)
		slog.Warn("could not renew the SPIFFE token, using the old one", "expires", s.expiry, "error", err)
		return s.token, nil
	default:
		return "", fmt.Errorf("get SPIFFE token for audience %q: %w", s.audience, err)
	}
}
