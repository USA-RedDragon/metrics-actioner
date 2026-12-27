package config_test

import (
	"strings"
	"testing"

	"github.com/USA-RedDragon/metrics-actioner/internal/config"
)

func TestValidateRejectsUnknownAction(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"", "rollout-restart", "SSH"} {
		cfg := config.Config{Actions: []config.Action{{Action: action}}}
		if err := cfg.Validate(); err == nil {
			t.Errorf("action %q: expected an error", action)
		}
	}
	for _, action := range []string{"rollout-restart-deployment", "ssh"} {
		cfg := config.Config{Actions: []config.Action{{Action: action}}}
		if err := cfg.Validate(); err != nil {
			t.Errorf("action %q: %v", action, err)
		}
	}
}

func TestValidateTalariaOptions(t *testing.T) {
	t.Parallel()
	const (
		pathKey = "tokenPath"
		urlKey  = "url"
	)
	for _, tc := range []struct {
		options config.Options
		badKey  string
	}{
		{},
		{options: config.Options{urlKey: "https://alerts.example.com/ingest", pathKey: "/example/token"}},
		{options: config.Options{urlKey: "/ingest"}, badKey: urlKey},
		{options: config.Options{urlKey: "ftp://alerts.example.com"}, badKey: urlKey},
		{options: config.Options{urlKey: "https://example@alerts.example.com"}, badKey: urlKey},
		{options: config.Options{pathKey: " "}, badKey: pathKey},
	} {
		cfg := config.Config{Actions: []config.Action{{Action: config.ActionTalaria, Options: tc.options}}}
		err := cfg.Validate()
		if tc.badKey == "" && err != nil {
			t.Errorf("options %v: unexpected validation error: %v", tc.options, err)
		}
		if tc.badKey != "" && (err == nil || !strings.Contains(err.Error(), tc.badKey)) {
			t.Errorf("options %v: got %v, want error naming %s", tc.options, err, tc.badKey)
		}
	}
}

func TestValidateRejectsBadTrustedProxies(t *testing.T) {
	t.Parallel()
	for _, proxy := range []string{"not-an-ip", "10.0.0.0/33", "1.2.3"} {
		cfg := config.Config{HTTP: config.HTTP{TrustedProxies: []string{proxyIP, proxy}}}
		if err := cfg.Validate(); err == nil {
			t.Errorf("trusted proxy %q: expected an error", proxy)
		}
	}
	cfg := config.Config{HTTP: config.HTTP{TrustedProxies: []string{proxyIP, proxyCIDR, "::1", "fd00::/8"}}}
	if err := cfg.Validate(); err != nil {
		t.Errorf("valid trusted proxies: %v", err)
	}
}
