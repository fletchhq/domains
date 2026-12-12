package domains_test

import (
	"errors"
	"testing"
	"time"

	"fletch.page/domains"
	"fletch.page/domains/memstore"
)

func TestNewClaim(t *testing.T) {
	now := time.Unix(100, 0)
	for _, c := range []struct {
		input, tenant string
		now           time.Time
	}{
		{"*.brand.com", "a", now}, {"brand.com", " \t", now}, {"brand.com", "a", time.Time{}},
	} {
		if d, err := domains.NewClaim(c.input, c.tenant, c.now); err == nil || d != (domains.Domain{}) {
			t.Errorf("accepted %+v", c)
		}
	}
	d, err := domains.NewClaim("https://Brand.COM./path", "a", now)
	if err != nil || d.Host != "brand.com" || !d.Apex || d.Token == "" || d.TenantID != "a" || d.State != domains.StatePendingDNS || d.CreatedAt != now || d.Issuable() {
		t.Fatalf("claim: %+v, %v", d, err)
	}
}

func TestOwnershipTXT(t *testing.T) {
	d := domains.Domain{Host: "shop.brand.com", Token: "proof"}
	var v domains.Verifier
	for label, want := range map[string]string{"": "_fletch-verify.shop.brand.com", "_custom": "_custom.shop.brand.com"} {
		v.TXTLabel = label
		if name, value, err := v.OwnershipTXT(d); err != nil || name != want || value != d.Token {
			t.Errorf("TXT = %q %q, %v", name, value, err)
		}
	}
	for _, bad := range []domains.Domain{{Host: d.Host}, {Host: d.Host, Token: " "}, {Host: "brand.com/path", Token: d.Token}, {Host: "co.uk", Token: d.Token}, {Host: "127.0.0.1", Token: d.Token}} {
		if name, value, err := v.OwnershipTXT(bad); err == nil || name != "" || value != "" {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestPendingExpired(t *testing.T) {
	var l domains.Lifecycle
	start := time.Unix(100, 0)
	d := domains.Domain{State: domains.StatePendingDNS, CreatedAt: start}
	deadline := start.Add(14 * 24 * time.Hour)
	if l.PendingExpired(d, deadline.Add(-time.Nanosecond)) || !l.PendingExpired(d, deadline) {
		t.Fatal("wrong default deadline")
	}
	l.PendingExpiry = time.Hour
	if !l.PendingExpired(d, start.Add(time.Hour)) || l.PendingExpired(domains.Domain{State: d.State}, deadline) {
		t.Fatal("wrong custom deadline or missing creation time")
	}
	for _, state := range []domains.State{domains.StateVerified, domains.StateActive, domains.StateDegraded, domains.StateSuspended} {
		d.State = state
		if l.PendingExpired(d, deadline) {
			t.Errorf("expired %s", state)
		}
	}
}

func TestRemoveAndReclaim(t *testing.T) {
	ctx := t.Context()
	old, err := domains.NewClaim("shop.brand.com", "a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	old.State = domains.StateActive
	store := memstore.New(old)
	resolver := domains.NewResolver(store)
	if d, err := resolver.Resolve(ctx, old.Host); err != nil || !d.Issuable() {
		t.Fatal("expected active domain")
	}
	if err := store.Delete(ctx, old.Host); err != nil {
		t.Fatal(err)
	}
	resolver.Invalidate(old.Host)
	if _, err := resolver.Resolve(ctx, old.Host); !errors.Is(err, domains.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	next, err := domains.NewClaim(old.Host, "b", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, next); err != nil {
		t.Fatal(err)
	}
	resolver.Invalidate(old.Host)
	if d, err := resolver.Resolve(ctx, old.Host); err != nil || d != next || d.Token == old.Token || d.Issuable() {
		t.Fatalf("reclaim: %+v, %v", d, err)
	}
}
