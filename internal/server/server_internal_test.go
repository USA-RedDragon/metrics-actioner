package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager"
	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/models"
	"github.com/USA-RedDragon/metrics-actioner/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/spf13/pflag"
)

const webhookPath = "/api/v1/webhooks/alertmanager"

func receiverFor(t *testing.T, rules []config.Action) *alertmanager.Receiver {
	t.Helper()
	r, err := alertmanager.NewReceiver(&rules, prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func router(cfg *config.HTTP, receiver *alertmanager.Receiver) *gin.Engine {
	r := gin.New()
	applyMiddleware(r, cfg, "api", receiver)
	applyRoutes(r)
	return r
}

func post(r http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, webhookPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type blockingAction struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingAction) Execute(ctx context.Context, _ *models.Webhook, _ map[string]string) error {
	close(b.started)
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPProfWriteTimeoutOnBothStacks(t *testing.T) {
	t.Parallel()
	cfg := &config.HTTP{PProf: config.PProf{Enabled: true}}
	s := NewServer(cfg, receiverFor(t, nil))
	if s.ipv4Server.WriteTimeout != pprofWriteTimeout {
		t.Errorf("IPv4 write timeout = %s, want %s", s.ipv4Server.WriteTimeout, pprofWriteTimeout)
	}
	if s.ipv6Server.WriteTimeout != pprofWriteTimeout {
		t.Errorf("IPv6 write timeout = %s, want %s", s.ipv6Server.WriteTimeout, pprofWriteTimeout)
	}
}

func TestWebhookRepliesWhileActionRuns(t *testing.T) {
	t.Parallel()
	receiver := receiverFor(t, []config.Action{{Action: "slow", MatchCommonLabels: config.Labels{"alertname": "Down"}}})
	slow := &blockingAction{started: make(chan struct{}), release: make(chan struct{})}
	receiver.RegisterAction("slow", slow)
	r := router(&config.HTTP{}, receiver)

	start := time.Now()
	w := post(r, `{"status":"firing","groupKey":"g1","commonLabels":{"alertname":"Down"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("handler took %s while the action was still running", elapsed)
	}

	select {
	case <-slow.started:
	case <-time.After(5 * time.Second):
		t.Fatal("action never started")
	}
	close(slow.release)
	if err := receiver.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTalariaForwardsOriginalWebhook(t *testing.T) {
	t.Parallel()
	const original = "{\n  \"version\": \"4\", \"status\": \"firing\", \"groupKey\": \"example\", \"extension\": true\n}\n"
	const endpoint = "/internal/alerts/v1"
	var requests atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != original {
			t.Errorf("body = %q, error = %v; want original webhook", body, err)
		}
		if req.Method != http.MethodPost || req.URL.Path != endpoint {
			t.Errorf("request = %s %s", req.Method, req.URL.Path)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer example-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := req.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(dest.Close)
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("example-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := prometheus.NewRegistry()
	rules := []config.Action{{Action: "talaria", Options: config.Options{"url": dest.URL + endpoint, "tokenPath": tokenPath}}}
	receiver, err := alertmanager.NewReceiver(&rules, registry)
	if err != nil {
		t.Fatal(err)
	}
	if w := post(router(&config.HTTP{}, receiver), original); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := receiver.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
	expected := `
# HELP metrics_actioner_action_failures_total Actions that returned an error, by action.
# TYPE metrics_actioner_action_failures_total counter
metrics_actioner_action_failures_total{action="rollout-restart-deployment"} 0
metrics_actioner_action_failures_total{action="ssh"} 0
metrics_actioner_action_failures_total{action="talaria"} 0
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(expected), "metrics_actioner_action_failures_total"); err != nil {
		t.Fatal(err)
	}
}

func TestTalariaForwardsResolvedWhileFiringIsInFlight(t *testing.T) {
	t.Parallel()
	const firingBody = `{"version":"4","status":"firing","groupKey":"example"}`
	const resolvedBody = `{"version":"4","status":"resolved","groupKey":"example"}`
	received := make(chan string, 4)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
		}
		select {
		case received <- string(body):
		case <-ctx.Done():
		}
		if string(body) == firingBody {
			<-ctx.Done()
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(dest.Close)
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("example-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte("actions:\n  - action: talaria\n    send_resolved: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	loader := config.NewLoader(flags)
	if err := flags.Set("config", configPath); err != nil {
		t.Fatal(err)
	}
	cfg, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Actions[0].Options = config.Options{"url": dest.URL, "tokenPath": tokenPath}
	receiver := receiverFor(t, cfg.Actions)
	r := router(&config.HTTP{}, receiver)
	for _, want := range []string{firingBody, resolvedBody} {
		if w := post(r, want); w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		select {
		case got := <-received:
			if got != want {
				t.Errorf("forwarded body = %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("did not receive %s", want)
		}
	}
	cancel()
	if err := receiver.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookRejectsOversizedBody(t *testing.T) {
	t.Parallel()
	r := router(&config.HTTP{}, receiverFor(t, nil))
	body := `{"status":"firing","padding":"` + strings.Repeat("x", 8<<20) + `"}`
	if w := post(r, body); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", w.Code)
	}
}

func TestWebhookRejectsBadPayload(t *testing.T) {
	t.Parallel()
	r := router(&config.HTTP{}, receiverFor(t, nil))
	for _, body := range []string{`{`, `{"status":"bogus"}`, `{"status":5}`, `{"status":"firing"} {}`} {
		if w := post(r, body); w.Code != http.StatusBadRequest {
			t.Errorf("body %s: status = %d, want 400", body, w.Code)
		}
	}
	if w := post(r, `{"status":"resolved"}`); w.Code != http.StatusOK {
		t.Errorf("resolved webhook: status = %d, want 200", w.Code)
	}
}
