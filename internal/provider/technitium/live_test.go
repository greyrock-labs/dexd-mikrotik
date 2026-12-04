package technitium

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/greyrock-labs/dexd-technitium/internal/dns"
	"github.com/greyrock-labs/dexd-technitium/internal/registry"
)

// TestLive_RoundTrip exercises a real Technitium server. It is skipped unless
// TECHNITIUM_INTEGRATION=1. It only ever touches TECHNITIUM_TEST_NAME,
// "a-" + TECHNITIUM_TEST_NAME and "c." + TECHNITIUM_TEST_NAME.
func TestLive_RoundTrip(t *testing.T) {
	if os.Getenv("TECHNITIUM_INTEGRATION") != "1" {
		t.Skip("set TECHNITIUM_INTEGRATION=1 to run against a real Technitium server")
	}
	skipTLS := false
	if v := os.Getenv("TECHNITIUM_SKIP_TLS_VERIFY"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			t.Fatalf("TECHNITIUM_SKIP_TLS_VERIFY: %v", err)
		}
		skipTLS = b
	}
	zone := strings.TrimSuffix(strings.ToLower(os.Getenv("TECHNITIUM_ZONE")), ".")
	if zone == "" {
		t.Fatal("TECHNITIUM_ZONE is required")
	}
	name := strings.ToLower(os.Getenv("TECHNITIUM_TEST_NAME"))
	if name == "" {
		name = "dexd-technitium-livetest." + zone
	}
	txtName := "a-" + name
	cnameName := "c." + name
	isTestName := func(n string) bool { return n == name || n == txtName || n == cnameName }

	c := NewClient(Options{
		BaseURL:       os.Getenv("TECHNITIUM_BASEURL"),
		Zone:          zone,
		Token:         os.Getenv("TECHNITIUM_TOKEN"),
		Username:      os.Getenv("TECHNITIUM_USERNAME"),
		Password:      os.Getenv("TECHNITIUM_PASSWORD"),
		SkipTLSVerify: skipTLS,
		Timeout:       15 * time.Second,
	})
	ctx := context.Background()

	// Track what we created, keyed by type and name. IDs change when a
	// value changes, so cleanup uses the latest one.
	created := map[string]dns.Record{}
	track := func(r dns.Record) { created[r.Type+" "+r.Name] = r }
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, r := range created {
			if err := c.DeleteRecord(cctx, r.ID, r.Name, r.Type); err != nil {
				t.Errorf("cleanup: delete %s %s: %v", r.Type, r.Name, err)
			}
		}
	})

	find := func(n, typ string) (dns.Record, bool) {
		recs, err := c.ListRecords(ctx)
		if err != nil {
			t.Fatalf("ListRecords: %v", err)
		}
		for _, r := range recs {
			if r.Name == n && r.Type == typ {
				return r, true
			}
		}
		return dns.Record{}, false
	}

	findValue := func(n, typ, value string) (dns.Record, bool) {
		recs, err := c.ListRecords(ctx)
		if err != nil {
			t.Fatalf("ListRecords: %v", err)
		}
		for _, r := range recs {
			if r.Name == n && r.Type == typ && r.Value == value {
				return r, true
			}
		}
		return dns.Record{}, false
	}

	info, err := c.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	t.Logf("technitium version %q", info.Version)

	// Refuse to run if the test names already exist, so we never adopt or
	// delete a pre-existing record.
	pre, err := c.ListRecords(ctx)
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	for _, r := range pre {
		if isTestName(r.Name) {
			t.Fatalf("test name already present (%s %s); remove it or pick another TECHNITIUM_TEST_NAME", r.Type, r.Name)
		}
	}

	// A record: create with a TTL, then update in place and keep the TTL.
	a, err := c.CreateRecord(ctx, dns.Record{Name: name, Type: "A", Value: "192.0.2.123", TTL: 120})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	track(a)
	got, ok := find(name, "A")
	if !ok || got.Value != "192.0.2.123" || got.TTL != 120 {
		t.Fatalf("A record after create: %+v (found=%v)", got, ok)
	}
	up, err := c.UpdateRecord(ctx, dns.Record{ID: got.ID, Name: name, Type: "A", Value: "192.0.2.124"})
	if err != nil {
		t.Fatalf("update A: %v", err)
	}
	track(up)
	if g, ok := find(name, "A"); !ok || g.Value != "192.0.2.124" || g.TTL != 120 {
		t.Fatalf("A record not updated in place with its TTL: %+v (found=%v)", g, ok)
	}

	// A foreign TXT at the same name stands in for external-dns's record.
	// Our TXT update and delete must leave it byte-identical.
	const foreignVal = "heritage=external-dns,external-dns/owner=livetest-foreign"
	foreign, err := c.CreateRecord(ctx, dns.Record{Name: txtName, Type: "TXT", Value: foreignVal})
	if err != nil {
		t.Fatalf("create foreign TXT: %v", err)
	}
	created["foreign "+txtName] = foreign
	foreignIntact := func(stage string) {
		t.Helper()
		recs, err := c.ListRecords(ctx)
		if err != nil {
			t.Fatalf("ListRecords: %v", err)
		}
		for _, r := range recs {
			if r.Name == txtName && r.Type == "TXT" && r.Value == foreignVal {
				return
			}
		}
		t.Fatalf("foreign TXT changed or missing after %s", stage)
	}

	// TXT record: value must round-trip byte-identical, then update.
	txtVal := registry.EncodeTXT("livetest", "docker/live")
	txt, err := c.CreateRecord(ctx, dns.Record{Name: txtName, Type: "TXT", Value: txtVal})
	if err != nil {
		t.Fatalf("create TXT: %v", err)
	}
	track(txt)
	gt, ok := findValue(txtName, "TXT", txtVal)
	if !ok {
		t.Fatalf("TXT value mangled: sent %q, got %+v (found=%v)", txtVal, gt, ok)
	}
	txtVal2 := registry.EncodeTXT("livetest", "docker/live2")
	ut, err := c.UpdateRecord(ctx, dns.Record{ID: gt.ID, Name: txtName, Type: "TXT", Value: txtVal2})
	if err != nil {
		t.Fatalf("update TXT: %v", err)
	}
	track(ut)
	if g, ok := findValue(txtName, "TXT", txtVal2); !ok {
		t.Fatalf("TXT not updated: %+v (found=%v)", g, ok)
	}
	foreignIntact("our TXT update")
	ourTXT, _ := findValue(txtName, "TXT", txtVal2)
	if err := c.DeleteRecord(ctx, ourTXT.ID, ourTXT.Name, ourTXT.Type); err != nil {
		t.Fatalf("delete our TXT: %v", err)
	}
	delete(created, "TXT "+txtName)
	if _, ok := findValue(txtName, "TXT", txtVal2); ok {
		t.Fatal("our TXT still present after delete")
	}
	foreignIntact("our TXT delete")

	// CNAME record: create, update in place.
	cn, err := c.CreateRecord(ctx, dns.Record{Name: cnameName, Type: "CNAME", Value: "target.example.com"})
	if err != nil {
		t.Fatalf("create CNAME: %v", err)
	}
	track(cn)
	gc, ok := find(cnameName, "CNAME")
	if !ok || gc.Value != "target.example.com" {
		t.Fatalf("CNAME after create: %+v (found=%v)", gc, ok)
	}
	uc, err := c.UpdateRecord(ctx, dns.Record{ID: gc.ID, Name: cnameName, Type: "CNAME", Value: "target2.example.com"})
	if err != nil {
		t.Fatalf("update CNAME: %v", err)
	}
	track(uc)
	if g, ok := find(cnameName, "CNAME"); !ok || g.Value != "target2.example.com" {
		t.Fatalf("CNAME not updated: %+v (found=%v)", g, ok)
	}

	// Delete everything, using IDs from a fresh list, and confirm it is gone.
	recs, err := c.ListRecords(ctx)
	if err != nil {
		t.Fatalf("list before delete: %v", err)
	}
	for _, r := range recs {
		if !isTestName(r.Name) {
			continue
		}
		if err := c.DeleteRecord(ctx, r.ID, r.Name, r.Type); err != nil {
			t.Fatalf("delete %s %s: %v", r.Type, r.Name, err)
		}
		delete(created, r.Type+" "+r.Name)
		if r.Value == foreignVal {
			delete(created, "foreign "+r.Name)
		}
	}
	if left := len(created); left != 0 {
		t.Fatalf("%d created records were not found in the list for deletion", left)
	}
	recs, err = c.ListRecords(ctx)
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	for _, r := range recs {
		if isTestName(r.Name) {
			t.Fatalf("record still present after delete: %+v", r)
		}
	}
}
