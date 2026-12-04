package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoadPolicy(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want Policy
	}{
		{name: "default", want: PolicySync},
		{name: "sync", env: "sync", want: PolicySync},
		{name: "upsert-only", env: "upsert-only", want: PolicyUpsertOnly},
		{name: "create-only", env: "create-only", want: PolicyCreateOnly},
		{name: "trim and lowercase", env: " UPSERT-ONLY ", want: PolicyUpsertOnly},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			if tt.env != "" {
				t.Setenv("POLICY", tt.env)
			}

			got, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.Policy != tt.want {
				t.Fatalf("Policy = %q, want %q", got.Policy, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidPolicy(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("POLICY", "delete-only")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "invalid POLICY") {
		t.Fatalf("Load() error = %q, want invalid policy error", err)
	}
}

func TestLoadDefaultsPolicyAndInterval(t *testing.T) {
	setRequiredEnv(t)

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Policy != PolicySync {
		t.Fatalf("Policy = %q, want %q", got.Policy, PolicySync)
	}
	if got.ReconcileInterval != 5*time.Minute {
		t.Fatalf("ReconcileInterval = %s, want 5m", got.ReconcileInterval)
	}
	if got.DefaultTTL != 0 || got.DefaultTTL.String() != "auto" {
		t.Fatalf("DefaultTTL = %q (%d), want auto", got.DefaultTTL.String(), got.DefaultTTL)
	}
	if got.MetricsAddr != ":8080" {
		t.Fatalf("MetricsAddr = %q, want :8080", got.MetricsAddr)
	}
	if got.OwnerID != "dexd-technitium" {
		t.Fatalf("OwnerID = %q, want dexd-technitium", got.OwnerID)
	}
}

func TestLoadDefaultTTL(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want DefaultTTL
	}{
		{name: "auto", env: "auto", want: 0},
		{name: "empty is auto", env: "", want: 0},
		{name: "trim and lowercase auto", env: " AUTO ", want: 0},
		{name: "numeric", env: "600", want: 600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("DEFAULT_TTL", tt.env)

			got, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.DefaultTTL != tt.want {
				t.Fatalf("DefaultTTL = %q (%d), want %d", got.DefaultTTL.String(), got.DefaultTTL, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidDefaultTTL(t *testing.T) {
	tests := []string{"0", "-1", "soon"}
	for _, ttl := range tests {
		t.Run(ttl, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("DEFAULT_TTL", ttl)

			_, err := Load()
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "invalid DEFAULT_TTL") {
				t.Fatalf("Load() error = %q, want invalid DEFAULT_TTL error", err)
			}
		})
	}
}

func TestLoadAllowsEmptyMetricsAddr(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("METRICS_ADDR", "")

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.MetricsAddr != "" {
		t.Fatalf("MetricsAddr = %q, want empty", got.MetricsAddr)
	}
}

func TestLoadRejectsNonPositiveReconcileInterval(t *testing.T) {
	tests := []string{"0s", "-1s"}
	for _, interval := range tests {
		t.Run(interval, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("RECONCILE_INTERVAL", interval)

			_, err := Load()
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "RECONCILE_INTERVAL must be positive") {
				t.Fatalf("Load() error = %q, want positive interval error", err)
			}
		})
	}
}

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("TECHNITIUM_BASEURL", "https://dns.example.com")
	t.Setenv("TECHNITIUM_ZONE", "example.com")
	t.Setenv("TECHNITIUM_TOKEN", "token")
	t.Setenv("TECHNITIUM_USERNAME", "")
	t.Setenv("TECHNITIUM_PASSWORD", "")
	t.Setenv("DEFAULT_TARGET", "10.0.0.1")
}

func TestLoad_RequiresBaseURLAndZone(t *testing.T) {
	for _, name := range []string{"TECHNITIUM_BASEURL", "TECHNITIUM_ZONE"} {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}

			_, err := Load()
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), name) {
				t.Fatalf("Load() error = %q, want it to name %s", err, name)
			}
		})
	}
}

func TestLoad_AuthExactlyOne(t *testing.T) {
	cases := []struct {
		name                  string
		token, user, password string
		wantErr               bool
	}{
		{"token only", "tok", "", "", false},
		{"username and password", "", "dexd", "secret", false},
		{"neither", "", "", "", true},
		{"token and username", "tok", "dexd", "secret", true},
		{"username without password", "", "dexd", "", true},
		{"password without username", "", "", "secret", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TECHNITIUM_TOKEN", tc.token)
			t.Setenv("TECHNITIUM_USERNAME", tc.user)
			t.Setenv("TECHNITIUM_PASSWORD", tc.password)
			_, err := Load()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "TECHNITIUM_TOKEN") {
				t.Fatalf("Load() error = %q, want it to name TECHNITIUM_TOKEN", err)
			}
		})
	}
}

func TestLoad_ZoneNormalised(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TECHNITIUM_ZONE", " Example.COM. ")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.TechnitiumZone != "example.com" {
		t.Fatalf("TechnitiumZone = %q, want example.com", got.TechnitiumZone)
	}
}

func TestLoad_TechnitiumDefaults(t *testing.T) {
	setRequiredEnv(t)

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.TechnitiumSkipTLSVerify {
		t.Fatal("TechnitiumSkipTLSVerify = true, want false")
	}
	if got.OwnerID != "dexd-technitium" {
		t.Fatalf("OwnerID = %q, want dexd-technitium", got.OwnerID)
	}
	if got.TechnitiumBaseURL != "https://dns.example.com" || got.TechnitiumToken != "token" {
		t.Fatalf("unexpected Technitium settings: %+v", got)
	}
}

func TestLoad_BaseURLMustBeHTTPS_or_HTTP(t *testing.T) {
	for _, bad := range []string{"192.0.2.1", "ftp://192.0.2.1", "https://"} {
		t.Run(bad, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TECHNITIUM_BASEURL", bad)

			_, err := Load()
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "TECHNITIUM_BASEURL") {
				t.Fatalf("Load() error = %q, want it to name TECHNITIUM_BASEURL", err)
			}
		})
	}
	setRequiredEnv(t)
	t.Setenv("TECHNITIUM_BASEURL", "http://192.0.2.1:8080")
	if _, err := Load(); err != nil {
		t.Fatalf("http base URL rejected: %v", err)
	}
}

func TestCleartextBaseURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://dns.example.com", false},
		{"http://192.0.2.1", true},
		{"HTTP://192.0.2.1", true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TECHNITIUM_BASEURL", tc.url)

			got, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.CleartextBaseURL() != tc.want {
				t.Fatalf("CleartextBaseURL() = %v, want %v", got.CleartextBaseURL(), tc.want)
			}
		})
	}
}
