package technitium

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/greyrock-labs/dexd-technitium/internal/dns"
	"github.com/greyrock-labs/dexd-technitium/internal/provider/technitium/technitiumtest"
	"github.com/greyrock-labs/dexd-technitium/internal/registry"
)

const foreignTXT = "heritage=external-dns,external-dns/owner=main,external-dns/resource=ingress/x/y"

func lastForm(t *testing.T, sim *technitiumtest.Sim, path string) url.Values {
	t.Helper()
	reqs := sim.Requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Path == path {
			return reqs[i].Form
		}
	}
	t.Fatalf("no request to %s", path)
	return nil
}

func listOne(t *testing.T, c *Client, name, typ string, pred func(dns.Record) bool) dns.Record {
	t.Helper()
	recs, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Name == name && r.Type == typ && (pred == nil || pred(r)) {
			return r
		}
	}
	t.Fatalf("no %s %s in %+v", typ, name, recs)
	return dns.Record{}
}

func TestIDRoundTrip(t *testing.T) {
	keys := []recordKey{
		{Type: "A", Name: "foo.example.com", Value: "192.0.2.1", TTL: 300},
		{Type: "TXT", Name: "a-foo.example.com", Value: `"heritage=x,y=z","q"`, TTL: 0, Disabled: true},
	}
	for _, k := range keys {
		got, err := decodeID(encodeID(k))
		if err != nil {
			t.Fatal(err)
		}
		if got != k {
			t.Errorf("round trip = %+v, want %+v", got, k)
		}
	}
	for _, bad := range []string{"", "garbage", "*1A"} {
		var dataErr *DataError
		if _, err := decodeID(bad); !errors.As(err, &dataErr) {
			t.Errorf("decodeID(%q) err = %v, want *DataError", bad, err)
		}
	}
}

func TestListRecords_FiltersAndMaps(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(
		technitiumtest.Record{Name: "Foo.Example.com", Type: "A", Value: "192.0.2.1", TTL: 600},
		technitiumtest.Record{Name: "www.example.com", Type: "CNAME", Value: "foo.example.com", TTL: 300},
		technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: "hello", TTL: 300},
		technitiumtest.Record{Name: "example.com", Type: "MX", Value: "mail.example.com", TTL: 300},
		technitiumtest.Record{Name: "off.example.com", Type: "A", Value: "192.0.2.2", TTL: 300, Disabled: true},
	)
	recs, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 4 {
		t.Fatalf("len = %d, want 4: %+v", len(recs), recs)
	}
	want := map[string]dns.Record{
		"A foo.example.com":     {Name: "foo.example.com", Type: "A", Value: "192.0.2.1", TTL: 600},
		"CNAME www.example.com": {Name: "www.example.com", Type: "CNAME", Value: "foo.example.com", TTL: 300},
		"TXT a-foo.example.com": {Name: "a-foo.example.com", Type: "TXT", Value: "hello", TTL: 300},
		"A off.example.com":     {Name: "off.example.com", Type: "A", Value: "192.0.2.2", TTL: 300},
	}
	for _, r := range recs {
		w, ok := want[r.Type+" "+r.Name]
		if !ok {
			t.Errorf("unexpected record %+v", r)
			continue
		}
		if r.Value != w.Value || r.TTL != w.TTL || r.ID == "" {
			t.Errorf("record = %+v, want %+v with an ID", r, w)
		}
	}
}

func TestCreate_A_FormFields(t *testing.T) {
	c, sim := newTestClient(t, func(o *Options) { o.DefaultTTL = 300 })
	r, err := c.CreateRecord(context.Background(), dns.Record{Name: "foo.example.com", Type: "A", Value: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	if r.ID == "" {
		t.Error("created record has no ID")
	}
	f := lastForm(t, sim, technitiumtest.PathAdd)
	want := map[string]string{
		"domain": "foo.example.com", "zone": "example.com", "type": "A", "ipAddress": "192.0.2.1",
		"ttl": "300", "comments": "dexd-technitium", "overwrite": "false",
	}
	for k, v := range want {
		if f.Get(k) != v {
			t.Errorf("form[%s] = %q, want %q", k, f.Get(k), v)
		}
	}
}

func TestCreate_AutoTTLOmitsTTL(t *testing.T) {
	c, sim := newTestClient(t, nil)
	if _, err := c.CreateRecord(context.Background(), dns.Record{Name: "foo.example.com", Type: "CNAME", Value: "bar.example.com"}); err != nil {
		t.Fatal(err)
	}
	f := lastForm(t, sim, technitiumtest.PathAdd)
	if f.Has("ttl") {
		t.Errorf("form has ttl %q, want none", f.Get("ttl"))
	}
	if f.Get("cname") != "bar.example.com" {
		t.Errorf("cname = %q", f.Get("cname"))
	}
}

func TestCreate_TXTUnquotedSplitTextFalse(t *testing.T) {
	c, sim := newTestClient(t, nil)
	value := registry.EncodeTXT("o", "docker/c")
	if _, err := c.CreateRecord(context.Background(), dns.Record{Name: "a-foo.example.com", Type: "TXT", Value: value}); err != nil {
		t.Fatal(err)
	}
	f := lastForm(t, sim, technitiumtest.PathAdd)
	if f.Get("text") != value || f.Get("splitText") != "false" {
		t.Errorf("text = %q splitText = %q", f.Get("text"), f.Get("splitText"))
	}
}

func TestUpdate_A_InPlaceKeepsTTLAndDisabled(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(technitiumtest.Record{Name: "foo.example.com", Type: "A", Value: "192.0.2.1", TTL: 600, Disabled: true})
	r := listOne(t, c, "foo.example.com", "A", nil)
	r.Value = "192.0.2.9"
	if _, err := c.UpdateRecord(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if countPath(sim, technitiumtest.PathAdd)+countPath(sim, technitiumtest.PathDelete) != 0 {
		t.Error("update used add or delete")
	}
	f := lastForm(t, sim, technitiumtest.PathUpdate)
	if f.Get("ipAddress") != "192.0.2.1" || f.Get("newIpAddress") != "192.0.2.9" ||
		f.Get("ttl") != "600" || f.Get("disable") != "true" || f.Get("comments") != "dexd-technitium" {
		t.Errorf("update form = %v", f)
	}
	got := sim.Records()
	if len(got) != 1 || got[0].Value != "192.0.2.9" || got[0].TTL != 600 || !got[0].Disabled {
		t.Errorf("records = %+v", got)
	}
}

func TestUpdate_CNAME(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(technitiumtest.Record{Name: "www.example.com", Type: "CNAME", Value: "old.example.com", TTL: 300})
	r := listOne(t, c, "www.example.com", "CNAME", nil)
	r.Value = "new.example.com"
	if _, err := c.UpdateRecord(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := sim.Records(); got[0].Value != "new.example.com" {
		t.Errorf("records = %+v", got)
	}
}

func ourTXT(owner string) string { return registry.EncodeTXT(owner, "docker/c") }

func TestUpdate_TXTLeavesForeignTXT(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(
		technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: foreignTXT, TTL: 300},
		technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: ourTXT("o"), TTL: 300},
	)
	r := listOne(t, c, "a-foo.example.com", "TXT", func(r dns.Record) bool { return r.Value == ourTXT("o") })
	r.Value = registry.EncodeTXT("o", "docker/d")
	if _, err := c.UpdateRecord(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	got := sim.Records()
	if got[0].Value != foreignTXT || got[1].Value != registry.EncodeTXT("o", "docker/d") {
		t.Errorf("records = %+v", got)
	}
}

func TestDelete_TXTLeavesForeignTXT(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(
		technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: foreignTXT, TTL: 300},
		technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: ourTXT("o"), TTL: 300},
	)
	r := listOne(t, c, "a-foo.example.com", "TXT", func(r dns.Record) bool { return r.Value == ourTXT("o") })
	if err := c.DeleteRecord(context.Background(), r.ID, r.Name, r.Type); err != nil {
		t.Fatal(err)
	}
	got := sim.Records()
	if len(got) != 1 || got[0].Value != foreignTXT {
		t.Errorf("records = %+v", got)
	}
}

func TestDelete_QuotedTXTSendsStoredValue(t *testing.T) {
	c, sim := newTestClient(t, nil)
	stored := `"` + ourTXT("o") + `"`
	sim.Seed(technitiumtest.Record{Name: "a-foo.example.com", Type: "TXT", Value: stored, TTL: 300})
	r := listOne(t, c, "a-foo.example.com", "TXT", nil)
	if rec, ok := registry.DecodeTXT(r.Value); !ok || rec.OwnerID != "o" {
		t.Fatalf("DecodeTXT(%q) = %+v, %v", r.Value, rec, ok)
	}
	if err := c.DeleteRecord(context.Background(), r.ID, r.Name, r.Type); err != nil {
		t.Fatal(err)
	}
	if f := lastForm(t, sim, technitiumtest.PathDelete); f.Get("text") != stored {
		t.Errorf("delete text = %q, want %q", f.Get("text"), stored)
	}
	if len(sim.Records()) != 0 {
		t.Errorf("records = %+v", sim.Records())
	}
}

func TestDelete_PermissionErrorSurfaces(t *testing.T) {
	c, sim := newTestClient(t, nil)
	sim.Seed(technitiumtest.Record{Name: "foo.example.com", Type: "A", Value: "192.0.2.1", TTL: 300})
	r := listOne(t, c, "foo.example.com", "A", nil)
	sim.FailNext(technitiumtest.PathDelete, "access denied")
	err := c.DeleteRecord(context.Background(), r.ID, r.Name, r.Type)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Message != "access denied" {
		t.Fatalf("err = %v, want *APIError access denied", err)
	}
}

func TestDelete_InvalidIDIsDataError(t *testing.T) {
	c, _ := newTestClient(t, nil)
	var dataErr *DataError
	if err := c.DeleteRecord(context.Background(), "*1A", "foo.example.com", "A"); !errors.As(err, &dataErr) {
		t.Fatalf("err = %v, want *DataError", err)
	}
}

func TestValidateRecord_ZoneScope(t *testing.T) {
	c, _ := newTestClient(t, nil)
	ok := []dns.Record{
		{Name: "app.example.com", Type: "A", Value: "192.0.2.1"},
		{Name: "app.example.com", Type: "CNAME", Value: "x.example.com"},
	}
	for _, r := range ok {
		if err := c.ValidateRecord(r); err != nil {
			t.Errorf("ValidateRecord(%+v) = %v", r, err)
		}
	}
	bad := []dns.Record{
		{Name: "example.com", Type: "A", Value: "192.0.2.1"},
		{Name: "app.other.org", Type: "A", Value: "192.0.2.1"},
		{Name: "badexample.com", Type: "A", Value: "192.0.2.1"},
		{Name: "*.example.com", Type: "A", Value: "192.0.2.1"},
		{Name: "app.example.com", Type: "MX", Value: "x"},
	}
	for _, r := range bad {
		var unsup *UnsupportedRecordError
		if err := c.ValidateRecord(r); !errors.As(err, &unsup) {
			t.Errorf("ValidateRecord(%+v) = %v, want *UnsupportedRecordError", r, err)
		}
	}

	prefixed, _ := newTestClient(t, func(o *Options) { o.TXTPrefix = "x.y." })
	if err := prefixed.ValidateRecord(dns.Record{Name: "app.example.com", Type: "A", Value: "192.0.2.1"}); err != nil {
		t.Errorf("prefixed: %v", err)
	}
}

func TestValidateRecord_TXTTooLong(t *testing.T) {
	c, _ := newTestClient(t, nil)
	long := make([]byte, 256)
	for i := range long {
		long[i] = 'x'
	}
	var unsup *UnsupportedRecordError
	if err := c.ValidateRecord(dns.Record{Name: "a-foo.example.com", Type: "TXT", Value: string(long)}); !errors.As(err, &unsup) {
		t.Errorf("err = %v, want *UnsupportedRecordError", err)
	}
}

func TestDryRun_NoMutatingRequests(t *testing.T) {
	c, sim := newTestClient(t, func(o *Options) { o.DryRun = true })
	sim.Seed(technitiumtest.Record{Name: "foo.example.com", Type: "A", Value: "192.0.2.1", TTL: 300})
	ctx := context.Background()
	r := listOne(t, c, "foo.example.com", "A", nil)
	if _, err := c.CreateRecord(ctx, dns.Record{Name: "bar.example.com", Type: "A", Value: "192.0.2.2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateRecord(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRecord(ctx, r.ID, r.Name, r.Type); err != nil {
		t.Fatal(err)
	}
	for _, req := range sim.Requests() {
		if req.Path != technitiumtest.PathLogin && req.Path != technitiumtest.PathList {
			t.Errorf("dry run sent %s", req.Path)
		}
	}
}
