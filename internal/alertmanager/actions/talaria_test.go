package actions_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/actions"
	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/models"
)

const (
	talariaURLKey       = "url"
	talariaTokenPathKey = "tokenPath"
	tokenExample        = "example-token"
)

func talariaTokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(tokenExample), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTalariaRetriesWithFreshToken(t *testing.T) {
	t.Parallel()
	path := talariaTokenFile(t)
	const rotated = "example-rotated-token"
	var requests atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		auth := req.Header.Get("Authorization")
		switch requests.Add(1) {
		case 1:
			if auth != "Bearer "+tokenExample {
				t.Errorf("first Authorization = %q", auth)
			}
			if err := os.WriteFile(path, []byte(rotated), 0o600); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			if auth != "Bearer "+rotated {
				t.Errorf("retry Authorization = %q", auth)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected extra request")
		}
	}))
	t.Cleanup(dest.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{RawBody: []byte(`{"version":"4"}`)}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: path})
	if err != nil || requests.Load() != 2 {
		t.Errorf("requests = %d, error = %v; want 2 requests and success", requests.Load(), err)
	}
}

func TestTalariaDoesNotRetryClientErrors(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(dest.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: talariaTokenFile(t)})
	if err == nil || !strings.Contains(err.Error(), "400") || requests.Load() != 1 {
		t.Errorf("requests = %d, error = %v; want 1 request and HTTP 400", requests.Load(), err)
	}
}

func TestTalariaDoesNotFollowMalformedRedirects(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Location", ":")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(dest.Close)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: talariaTokenFile(t)})
	if err == nil || !strings.Contains(err.Error(), "302") || requests.Load() != 1 {
		t.Errorf("requests = %d, error = %v; want 1 request and HTTP 302", requests.Load(), err)
	}
}

func TestTalariaRetriesConnectionErrors(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(dest.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: talariaTokenFile(t)})
	if err != nil || requests.Load() != 2 {
		t.Errorf("requests = %d, error = %v; want 2 requests and success", requests.Load(), err)
	}
}

func TestTalariaRejectsMalformedTokenWithoutRetry(t *testing.T) {
	t.Parallel()
	path := talariaTokenFile(t)
	if err := os.WriteFile(path, []byte("example\x00token"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("sent a request with malformed credentials")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(dest.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: path})
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "token file") {
		t.Errorf("error = %v; want a local token validation failure", err)
	}
}

func TestTalariaStopsRetryingOnCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		cancel()
	}))
	t.Cleanup(dest.Close)
	err := (&actions.Talaria{}).Execute(ctx, &models.Webhook{}, map[string]string{talariaURLKey: dest.URL, talariaTokenPathKey: talariaTokenFile(t)})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v; want context cancellation", err)
	}
}
