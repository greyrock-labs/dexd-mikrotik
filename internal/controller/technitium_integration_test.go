package controller

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/greyrock-labs/dexd-technitium/internal/config"
	"github.com/greyrock-labs/dexd-technitium/internal/provider/technitium"
	"github.com/greyrock-labs/dexd-technitium/internal/provider/technitium/technitiumtest"
	"github.com/greyrock-labs/dexd-technitium/internal/registry"
	"github.com/greyrock-labs/dexd-technitium/internal/source"
)

func newSimProvider(t *testing.T, sim *technitiumtest.Sim) *technitium.Client {
	t.Helper()
	return technitium.NewClient(technitium.Options{
		BaseURL:       sim.URL,
		Zone:          technitiumtest.Zone,
		Username:      sim.Username(),
		Password:      sim.Password(),
		SkipTLSVerify: true,
		DefaultTTL:    300,
	})
}

func reconcileOnce(t *testing.T, sim *technitiumtest.Sim, endpoints ...*source.Endpoint) {
	t.Helper()
	src := &fakeSource{endpoints: endpoints}
	New(src, newSimProvider(t, sim), testOwner, "", config.PolicySync, time.Hour).reconcile(context.Background())
}

// finalState summarises simulator records as "TYPE name=value" lines, sorted.
func finalState(sim *technitiumtest.Sim) []string {
	recs := sim.Records()
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Type+" "+r.Name+"="+r.Value)
	}
	sort.Strings(out)
	return out
}

func assertState(t *testing.T, sim *technitiumtest.Sim, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := finalState(sim)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("simulator records:\n got %q\nwant %q", got, want)
	}
}

func txtLine(recordType, host string) string {
	return "TXT " + registry.TXTKey("", recordType, host) + "=" + registry.EncodeTXT(testOwner, "docker/"+host)
}

func pathCount(sim *technitiumtest.Sim, path string) int {
	n := 0
	for _, r := range sim.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

func TestReconcileWithTechnitium_CreatesPair(t *testing.T) {
	sim := technitiumtest.New(t)

	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.10"))

	assertState(t, sim,
		"A foo.example.com=192.0.2.10",
		txtLine("A", "foo.example.com"),
	)
	// The ownership TXT must be created before the record it guards.
	var order []string
	for _, r := range sim.Requests() {
		if r.Path == technitiumtest.PathAdd {
			order = append(order, r.Form.Get("domain"))
			if r.Form.Get("comments") != "dexd-technitium" || r.Form.Get("overwrite") != "false" {
				t.Errorf("add form = %v", r.Form)
			}
		}
	}
	if len(order) != 2 || order[0] != registry.TXTKey("", "A", "foo.example.com") || order[1] != "foo.example.com" {
		t.Fatalf("create order = %v, want TXT then A", order)
	}
}

func TestReconcileWithTechnitium_UpdateInPlace(t *testing.T) {
	sim := technitiumtest.New(t)
	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.10"))
	adds, deletes := pathCount(sim, technitiumtest.PathAdd), pathCount(sim, technitiumtest.PathDelete)

	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.11"))

	assertState(t, sim,
		"A foo.example.com=192.0.2.11",
		txtLine("A", "foo.example.com"),
	)
	if pathCount(sim, technitiumtest.PathAdd) != adds || pathCount(sim, technitiumtest.PathDelete) != deletes {
		t.Error("value change used add or delete instead of update")
	}
	if pathCount(sim, technitiumtest.PathUpdate) == 0 {
		t.Error("no update request")
	}
}

func TestReconcileWithTechnitium_ReplacesAWithCNAME(t *testing.T) {
	sim := technitiumtest.New(t)
	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.10"))

	reconcileOnce(t, sim, epType("foo.example.com", "target.example.com", "CNAME"))

	assertState(t, sim,
		"CNAME foo.example.com=target.example.com",
		txtLine("CNAME", "foo.example.com"),
	)
}

func TestReconcileWithTechnitium_DeletesPair(t *testing.T) {
	sim := technitiumtest.New(t)
	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.10"))

	reconcileOnce(t, sim)

	assertState(t, sim)
}

func TestReconcile_ForeignRecordsUntouched(t *testing.T) {
	sim := technitiumtest.New(t)
	foreign := []technitiumtest.Record{
		{Name: "ext.example.com", Type: "A", Value: "192.0.2.50", TTL: 300},
		{Name: "k8s.main.a-ext.example.com", Type: "TXT", Value: "heritage=external-dns,external-dns/owner=main,external-dns/resource=ingress/x/y", TTL: 300},
		{Name: "hand.example.com", Type: "A", Value: "192.0.2.51", TTL: 600, Comments: "by hand"},
	}
	sim.Seed(foreign...)

	reconcileOnce(t, sim, ep("foo.example.com", "192.0.2.10"))
	reconcileOnce(t, sim)

	got := sim.Records()
	if len(got) != len(foreign) {
		t.Fatalf("records = %+v, want only the foreign ones", got)
	}
	for i := range foreign {
		if got[i] != foreign[i] {
			t.Errorf("record %d = %+v, want %+v", i, got[i], foreign[i])
		}
	}
}

func TestReconcile_OutOfZoneSkipped(t *testing.T) {
	sim := technitiumtest.New(t)

	reconcileOnce(t, sim,
		ep("app.other.org", "192.0.2.20"),
		ep("example.com", "192.0.2.21"),
		ep("*.s3.example.com", "192.0.2.22"),
		ep("app.example.com", "192.0.2.10"),
	)

	// Out-of-zone, apex and wildcard names are skipped; the rest applies.
	assertState(t, sim,
		"A app.example.com=192.0.2.10",
		txtLine("A", "app.example.com"),
	)
}

func TestReconcile_OversizedOwnershipTXTSkipped(t *testing.T) {
	sim := technitiumtest.New(t)
	long := ep("long.example.com", "192.0.2.30")
	long.Resource = "docker/" + strings.Repeat("x", 250)

	reconcileOnce(t, sim, long, ep("app.example.com", "192.0.2.10"))

	// The ownership TXT would exceed 255 bytes, so the hostname is skipped
	// before anything is written; the rest still applies.
	assertState(t, sim,
		"A app.example.com=192.0.2.10",
		txtLine("A", "app.example.com"),
	)
	for _, r := range sim.Requests() {
		if r.Path == technitiumtest.PathAdd && strings.Contains(r.Form.Get("domain"), "long.example.com") {
			t.Errorf("sent add for oversized endpoint: %v", r.Form)
		}
	}
}
