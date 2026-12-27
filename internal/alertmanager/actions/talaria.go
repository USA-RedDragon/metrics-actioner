package actions

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/models"
)

const (
	defaultTalariaURL      = "http://talaria-hub.talaria-hub.svc.cluster.local:8082/internal/alerts/v1"
	defaultTalariaAuthFile = "/var/run/secrets/talaria/token"
)

type Talaria struct{}

func (*Talaria) Execute(ctx context.Context, webhook *models.Webhook, options map[string]string) error {
	endpoint := cmp.Or(options["url"], defaultTalariaURL)
	tokenPath := cmp.Or(options["tokenPath"], defaultTalariaAuthFile)
	transport := &http.Transport{ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	for delay := 250 * time.Millisecond; ; delay = min(2*delay, 10*time.Second) {
		if err := ctx.Err(); err != nil {
			return err
		}
		retry, err := sendTalaria(ctx, transport, endpoint, tokenPath, webhook.RawBody)
		if !retry {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		case <-time.After(delay):
		}
	}
}

func sendTalaria(ctx context.Context, transport http.RoundTripper, endpoint, tokenPath string, body []byte) (bool, error) {
	token, err := os.ReadFile(tokenPath)
	if err != nil {
		return false, fmt.Errorf("read Talaria token: %w", err)
	}
	credential := strings.TrimSpace(string(token))
	const bearerAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~+/="
	if credential == "" || strings.IndexFunc(credential, func(r rune) bool { return !strings.ContainsRune(bearerAlphabet, r) }) >= 0 {
		return false, errors.New("Talaria token file does not contain a single bearer token")
	}
	requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("create Talaria request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return true, fmt.Errorf("send Talaria request: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp.StatusCode >= http.StatusInternalServerError && resp.StatusCode < 600, fmt.Errorf("Talaria returned HTTP %d", resp.StatusCode)
	}
	return false, nil
}
