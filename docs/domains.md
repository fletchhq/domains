# Domains

`fletch.page/domains` serves customer-owned domains attached at runtime: lookup, DNS ownership and routing verification, a lifecycle state machine, and an on-demand TLS ask endpoint. It is a standalone module with no framework dependency; outside the standard library it needs only `golang.org/x/net` (and the `x/text` packages `idna` uses). It works with any `net/http` router. Host routing itself (`r.Host("{site}.platform.com")`) belongs to Fletch's `router`.

```go
import (
	"fletch.page/domains"
	"fletch.page/domains/memstore"
)
```

## Claim a host

Call `domains.NewClaim(input, tenantID, now)` with the authenticated tenant's ID and a nonzero creation time. It returns a `pending_dns` domain with a fresh token. It does not reserve the name.

1. Check `d.Host` against every platform zone with `domains.IsUnderZone`. Reject matches, including the zone itself. `NewClaim` calls `Normalize`, so you check the canonical A-label even if someone pasted a URL or typed a Unicode name. `d.Apex` tells you which routing instructions to show.
2. Insert the claim under a unique constraint on `Host`. If two tenants race, only one should succeed. Never use `Writer.Save` as a lock: it can replace an existing row.
3. After commit, invalidate the host on every replica and show the successful claimant the DNS instructions below.

Implement `Store.Lookup` for reads. The optional `Writer` provides `Save`, but your app owns authorization, transactions and deletion. Use `memstore` in tests and run the `domainstest` contract suite against your store.

## Resolver and Middleware

Wrap your store with `domains.NewResolver(store, ...)` to cache lookups and coalesce misses:

```go
resolver := domains.NewResolver(
	store,
	domains.WithPositiveTTL(60*time.Second),
	domains.WithNegativeTTL(30*time.Second),
)

custom := r.Host("*", resolver.Middleware(domains.WithNotFound(domainNotFound)))
```

- `WithPositiveTTL` defaults to `60s`; `WithNegativeTTL` to `30s`.
- `WithMaxEntries` defaults to 100k positive and 10k negative entries in separate bounded LRUs, so random-host scans cannot evict active customer domains.
- Per-host singleflight collapses concurrent cache misses into one store lookup.

`resolver.Middleware(domains.WithNotFound(h))` serves `active` and `degraded` domains only and attaches the `Domain` to the request context. Read it downstream with `domains.FromContext(ctx)`.

## Verification and Lifecycle

Call `name, value, err := verifier.OwnershipTXT(d)` with the same `Verifier` you use for checks. It requires a normalized host and a nonblank token. Show the tenant the returned name (by default `_fletch-verify.<host>`, or set `TXTLabel`) and the raw token as the TXT value. A dangling CNAME alone cannot prove ownership.

`Verify` accepts a TXT record **containing** the token. If you require an exact value such as `brand=<token>`, implement `domains.Checker` with that policy. Changing `TXTLabel` changes only the record name.

| Domain type | Customer DNS records | Rules and edge cases |
| --- | --- | --- |
| Subdomain (`app.brand.com`) | `TXT _fletch-verify.app.brand.com = <token>`<br>`CNAME app.brand.com -> sites.platform.com` | Fallback: all `A`/`AAAA` answers must belong to allowed ingress IPs. |
| Apex (`brand.com`) | `TXT _fletch-verify.brand.com = <token>`<br>`A brand.com -> <ingress-ipv4>` | `CNAME` is invalid at the apex (RFC 1034). Add `AAAA` only if IPv6 ingress works end-to-end. |

Two DNS issues to call out in your tenant setup instructions:

- **Stray `AAAA` records:** ACME prefers IPv6. An old `AAAA` record pointed at another host fails verification with `aaaa_elsewhere`.
- **Proxied CDNs:** proxied mode (such as Cloudflare orange cloud) is not supported. Customers must use DNS-only.

If you enable `Verifier.HTTPProbe`, serve `domains.WellKnownHandler(resolver)` at `/.well-known/fletch-domain/` outside the serving middleware so pending hosts can answer. Restrict outbound HTTP and HTTPS probes to trusted ingress destinations. Tenants control DNS, so enforce this at connection time, not just during the initial lookup.

### Run checks and persist the result

Your job sets the schedule. Call `out, err := lifecycle.Advance(ctx, verifier, d, now)` for one step. If you already have the check result, use `Claimed`, `HTTPSReady` or `Rechecked` instead. A zero-value `domains.Lifecycle` uses these defaults:

| State | What the next check does | Ask | Serve traffic |
| --- | --- | --- | --- |
| `pending_dns` | Ownership and routing together move the claim to `verified`. | No | No |
| `verified` | `ProbeHTTPS` must complete a trusted TLS handshake. Any HTTP status moves the host to `active`. | Yes | No |
| `active` | Three consecutive routing failures move the host to `degraded`. | Yes | Yes |
| `degraded` | Routing recovery restores `active`. A continued failure at or after seven days in this state moves it to `suspended`. | Yes | Yes |
| `suspended` | The existing tenant must prove ownership and routing again to return to `verified`. | No | No |

Only routing counts on active and degraded rechecks. On a successful job run, persist `out.Domain` even if `out.Changed` is false: the failure count or check time may have changed. If `out.Expired` is true, conditionally delete the claim instead.

### Expiry, removal and reuse

`lifecycle.PendingExpired(d, now)` reports age only: the domain must be pending with a known creation time and at least `PendingExpiry` old (default 14 days). Nothing deletes it automatically. `Claimed` accepts valid proof and routing even after the deadline. Only a failed pending check at or beyond the deadline sets `Expired`.

- Authorize removal against the owning tenant. Condition every job update and delete on the host, tenant, version and token you read. Advance the version on writes. If no row matches, discard the stale result.
- Reclaim only a released host or an expired, never-verified claim under an atomic condition. Suspension does not release a name. Start every new claim with `NewClaim` so the previous TXT record cannot prove ownership.
- After each committed change, publish `domains.changed` and call `resolver.Invalidate(host)` on every replica to clear both positive and negative entries. On removal or reassignment, evict cached HTML and invalidate host-bound sessions before reuse. Check the tenant on in-flight work: eviction cannot cancel a lookup already underway.
- Removal stops future approvals once resolvers see the change. It cannot revoke a certificate already issued.

## On-Demand TLS Ask Endpoint

Keep Ask off the public router. Configure a trusted local relay for Caddy to send `GET /_fletch/tls/ask?domain=shop.brand.com` with one `X-Ship-Ask-Token` header. Replace any incoming token at the relay. Use a separate random secret of at least 32 visible ASCII characters without commas, never the tenant's public TXT token. Keep headers and query strings out of logs.

In a Fletch app, register the listener with the app lifecycle:

```go
var ask *domains.AskServer
app.OnStart(func(context.Context) error {
    s, err := domains.ListenAsk("127.0.0.1:5455", "/_fletch/tls/ask", token, resolver)
    if err != nil {
        return err
    }
    ask = s
    go func() {
        if err := s.Wait(); err != nil {
            log.Print("TLS ask listener stopped unexpectedly")
        }
    }()
    return nil
})
app.OnShutdown(func(ctx context.Context) error {
    if ask == nil {
        return nil
    }
    return ask.Shutdown(ctx)
})
```

`ListenAsk` validates and binds before returning. Use a numeric loopback address with a nonzero port, without a zone. `ask.Addr()` reports the bound address. `Wait` reports a serve failure or returns nil on normal shutdown. `Shutdown` drains requests and is safe to repeat. This listener does not appear in app route inspection.

Only direct peers `127.0.0.1` and `::1` qualify. Forwarded headers cannot grant access. The server accepts only GET at the exact clean path with one `domain` parameter containing a bare DNS name without a port. Responses are empty: `200` for an issuable host, `403` for a failed guard, `404` for wrong methods, paths, invalid queries or unapproved names, and `503` on store failure. Set rate limits at the relay and bound database operations in your store.

If you manage your own private listener, `domains.AskHandler` is the lower-level GET/HEAD handler. It checks the first header and query values. Configure `WithAskToken` and `WithAskPeers` together: every guard must pass. Without a guard it denies access unless you opt into `WithInsecureNoGuard` for local development. `WithAllowHost` approves extra names, not callers.

## Local Development

`domains.DevAlwaysVerified(store)` makes every host `Normalize` accepts resolve as an active domain, so flows work on names such as `brand-a.shop.localhost` with no DNS. Never use it in production.

## Example

[`examples/multisite`](../examples/multisite) is a separate module that runs the full pattern on Fletch: two brands with their own asset bundles, an admin host, `{site}` tenant subdomains, customer domains through `domains` and the ask endpoint, and a sign-in handoff from a platform host to a customer domain. It pins the Fletch modules to a `main` pseudo-version.

## Cross-Host Notes (Fletch)

These belong to the Fletch modules, not to `domains`; see Fletch's hosting guide for detail.

- Session cookies are host-only by default; opt into a parent domain only for first-party hosts and return `""` for custom domains.
- Keep OAuth callbacks on one platform host and hand the user to the custom domain with `auth/handoff`, checking `domains.FromContext(ctx)` against the token's tenant.
- Bind Live sessions to a host with `live.WithHostBinding()`.
- Never build mail or job links from the request `Host`; store a primary host per tenant.
