package svid

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const lifetime = 5 * time.Minute

// fakeSpire gives out token-1, token-2 and so on, or an error.
type fakeSpire struct {
	calls atomic.Int32
	down  atomic.Bool
	delay time.Duration
}

func (f *fakeSpire) fetch(ctx context.Context, _ string) (string, time.Time, error) {
	n := f.calls.Add(1)
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return "", time.Time{}, ctx.Err()
	}
	if f.down.Load() {
		return "", time.Time{}, errors.New("spire is down")
	}
	return fmt.Sprintf("token-%d", n), time.Now().Add(lifetime), nil
}

func wantToken(t *testing.T, s *Source, want string) {
	t.Helper()
	got, err := s.Token(t.Context())
	if err != nil || got != want {
		t.Fatalf("Token() = %q, %v, want %q", got, err, want)
	}
}

func TestToken_Cached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spire := &fakeSpire{}
		s := NewSource("aud", spire.fetch)
		wantToken(t, s, "token-1")
		wantToken(t, s, "token-1")
		if n := spire.calls.Load(); n != 1 {
			t.Errorf("%d requests to SPIRE, want 1", n)
		}
	})
}

func TestToken_RenewedAtHalfLife(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("aud", (&fakeSpire{}).fetch)
		wantToken(t, s, "token-1")
		time.Sleep(2*time.Minute + 29*time.Second)
		wantToken(t, s, "token-1")
		time.Sleep(2 * time.Second)
		wantToken(t, s, "token-2")
	})
}

func TestToken_OldTokenWhenRenewalFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spire := &fakeSpire{}
		s := NewSource("aud", spire.fetch)
		wantToken(t, s, "token-1")
		spire.down.Store(true)
		time.Sleep(3 * time.Minute)
		wantToken(t, s, "token-1")
		wantToken(t, s, "token-1")
		if n := spire.calls.Load(); n != 2 {
			t.Errorf("%d requests to SPIRE, want 2: no new try within 10 seconds", n)
		}
		spire.down.Store(false)
		time.Sleep(11 * time.Second)
		wantToken(t, s, "token-3")
	})
}

func TestToken_ErrorWhenExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spire := &fakeSpire{}
		s := NewSource("aud", spire.fetch)
		wantToken(t, s, "token-1")
		spire.down.Store(true)
		time.Sleep(lifetime - 9*time.Second)
		if got, err := s.Token(t.Context()); err == nil {
			t.Fatalf("Token() = %q, want an error", got)
		}
	})
}

func TestToken_OneFetchAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spire := &fakeSpire{delay: time.Second}
		s := NewSource("aud", spire.fetch)
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if _, err := s.Token(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n := spire.calls.Load(); n != 1 {
			t.Errorf("%d requests to SPIRE, want 1", n)
		}
	})
}

func TestToken_CallerCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("aud", (&fakeSpire{delay: 3 * time.Second}).fetch)
		go func() { _, _ = s.Token(t.Context()) }()
		synctest.Wait() // the first caller waits for SPIRE

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		if _, err := s.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want deadline exceeded", err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("waited %v after a limit of 1s", waited)
		}
		wantToken(t, s, "token-1")
	})
}

func TestToken_FetchHasTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("aud", (&fakeSpire{delay: time.Hour}).fetch)
		start := time.Now()
		if _, err := s.Token(t.Context()); err == nil {
			t.Fatal("want an error")
		}
		if waited := time.Since(start); waited != fetchTimeout {
			t.Errorf("waited %v, want %v", waited, fetchTimeout)
		}
	})
}

func TestToken_ErrorHasNoToken(t *testing.T) {
	s := NewSource("https://issuer", func(context.Context, string) (string, time.Time, error) {
		return "secret-token", time.Time{}, errors.New("broken")
	})
	_, err := s.Token(t.Context())
	if err == nil || !strings.Contains(err.Error(), "https://issuer") || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("error = %v, want one with the audience and without the token", err)
	}
}
