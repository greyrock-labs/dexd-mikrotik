package technitium

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/greyrock-labs/dexd-technitium/internal/provider/technitium/technitiumtest"
	"github.com/prometheus/client_golang/prometheus"
)

// newTestClient returns a client using username/password auth against a
// fresh simulator.
func newTestClient(t *testing.T, mut func(*Options)) (*Client, *technitiumtest.Sim) {
	t.Helper()
	sim := technitiumtest.New(t)
	o := Options{
		BaseURL: sim.URL, Zone: technitiumtest.Zone,
		Username: sim.Username(), Password: sim.Password(), SkipTLSVerify: true,
	}
	if mut != nil {
		mut(&o)
	}
	return NewClient(o), sim
}

func countPath(sim *technitiumtest.Sim, path string) int {
	n := 0
	for _, r := range sim.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

func TestProbe_LoginThenList(t *testing.T) {
	c, sim := newTestClient(t, nil)
	info, err := c.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "14.0" {
		t.Errorf("Version = %q, want 14.0", info.Version)
	}
	reqs := sim.Requests()
	if len(reqs) != 2 || reqs[0].Path != technitiumtest.PathLogin || reqs[1].Path != technitiumtest.PathList {
		t.Fatalf("requests = %+v, want login then list", reqs)
	}
	login := reqs[0].Form
	if login.Get("user") != sim.Username() || login.Get("pass") != sim.Password() || login.Get("includeInfo") != "true" {
		t.Errorf("login form = %v", login)
	}
	if reqs[0].Auth != "" {
		t.Errorf("login sent Authorization %q", reqs[0].Auth)
	}
	if reqs[1].Auth == "" || reqs[1].Auth == "Bearer "+sim.APIToken() {
		t.Errorf("list Authorization = %q, want the session token", reqs[1].Auth)
	}
	list := reqs[1].Form
	if list.Get("domain") != "example.com" || list.Get("zone") != "example.com" || list.Get("listZone") != "true" {
		t.Errorf("list form = %v", list)
	}
}

func TestProbe_StaticToken(t *testing.T) {
	c, sim := newTestClient(t, func(o *Options) {
		o.Username, o.Password = "", ""
		o.Token = "static-api-token"
	})
	info, err := c.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "" {
		t.Errorf("Version = %q, want empty with a static token", info.Version)
	}
	if n := countPath(sim, technitiumtest.PathLogin); n != 0 {
		t.Errorf("login requests = %d, want 0", n)
	}
	reqs := sim.Requests()
	if got := reqs[len(reqs)-1].Auth; got != "Bearer "+sim.APIToken() {
		t.Errorf("Authorization = %q", got)
	}
}

func TestProbe_BadPassword(t *testing.T) {
	c, _ := newTestClient(t, func(o *Options) { o.Password = "wrong" })
	_, err := c.Probe(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != "error" {
		t.Fatalf("err = %v, want *APIError with Status error", err)
	}
}

func TestRequests_ArePOSTFormNoQuery(t *testing.T) {
	c, sim := newTestClient(t, nil)
	if _, err := c.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range sim.Requests() {
		if r.Method != http.MethodPost {
			t.Errorf("%s method = %s, want POST", r.Path, r.Method)
		}
		if r.Query != "" {
			t.Errorf("%s has URL query %q", r.Path, r.Query)
		}
	}
}

func TestSessionExpiry_ReloginOnce(t *testing.T) {
	c, sim := newTestClient(t, nil)
	ctx := context.Background()
	if _, err := c.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	sim.ExpireSessions()
	if _, err := c.Probe(ctx); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if n := countPath(sim, technitiumtest.PathLogin); n != 2 {
		t.Errorf("login requests = %d, want 2", n)
	}
}

func TestStaticTokenInvalid_NoRelogin(t *testing.T) {
	c, sim := newTestClient(t, func(o *Options) {
		o.Username, o.Password = "", ""
		o.Token = "bogus"
	})
	_, err := c.Probe(context.Background())
	if !IsInvalidToken(err) {
		t.Fatalf("err = %v, want invalid token", err)
	}
	if n := countPath(sim, technitiumtest.PathLogin); n != 0 {
		t.Errorf("login requests = %d, want 0", n)
	}
}

func TestStatusError_IsAPIError(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.FailNext(technitiumtest.PathList, "boom")
	_, err := c.Probe(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusOK || apiErr.Message != "boom" || apiErr.Status != "error" {
		t.Errorf("apiErr = %+v", apiErr)
	}
}

func TestHTTPError_IsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := NewClient(Options{BaseURL: srv.URL, Zone: "example.com", Token: "t"})
	_, err := c.Probe(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("err = %v, want *APIError with HTTP 502", err)
	}
}

func TestTLS_VerifyByDefault(t *testing.T) {
	sim := technitiumtest.New(t)
	strict := NewClient(Options{BaseURL: sim.URL, Zone: technitiumtest.Zone, Token: sim.APIToken()})
	_, err := strict.Probe(context.Background())
	var netErr *NetworkError
	if !errors.As(err, &netErr) {
		t.Fatalf("err = %v, want *NetworkError", err)
	}
	lax := NewClient(Options{BaseURL: sim.URL, Zone: technitiumtest.Zone, Token: sim.APIToken(), SkipTLSVerify: true})
	if _, err := lax.Probe(context.Background()); err != nil {
		t.Fatalf("skip verify: %v", err)
	}
}

func TestClient_Timeout(t *testing.T) {
	c, sim := newTestClient(t, func(o *Options) { o.Timeout = 50 * time.Millisecond })
	sim.Delay = 200 * time.Millisecond
	_, err := c.Probe(context.Background())
	var netErr *NetworkError
	if !errors.As(err, &netErr) {
		t.Fatalf("err = %v, want *NetworkError", err)
	}
}

// providerAPIErrors reads dexd_technitium_provider_errors_total{type="api"}.
func providerAPIErrors(t *testing.T) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range families {
		if mf.GetName() != "dexd_technitium_provider_errors_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "type" && l.GetValue() == "api" {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func TestSessionExpiry_RecoveredIsNotAProviderError(t *testing.T) {
	c, sim := newTestClient(t, nil)
	ctx := context.Background()
	if _, err := c.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	before := providerAPIErrors(t)
	sim.ExpireSessions()
	if _, err := c.ListRecords(ctx); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if got := providerAPIErrors(t); got != before {
		t.Errorf("provider api errors went %v -> %v for a recovered session", before, got)
	}
}

func TestStaticTokenInvalid_IsAProviderError(t *testing.T) {
	c, _ := newTestClient(t, func(o *Options) {
		o.Username, o.Password = "", ""
		o.Token = "bogus"
	})
	before := providerAPIErrors(t)
	if _, err := c.ListRecords(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if got := providerAPIErrors(t); got != before+1 {
		t.Errorf("provider api errors went %v -> %v, want +1", before, got)
	}
}
