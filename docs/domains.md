# Domains

`github.com/fletchhq/domains` serves customer-owned domains attached at runtime: lookup, DNS ownership and routing verification, a lifecycle state machine, and an on-demand TLS ask endpoint. It is a standalone module with no framework dependency; outside the standard library it needs only `golang.org/x/net` (and the `x/text` packages `idna` uses). It works with any `net/http` router. Host routing itself (`r.Host("{site}.platform.com")`) belongs to Fletch's `router`.

```go
import (
	"github.com/fletchhq/domains"
	"github.com/fletchhq/domains/memstore"
)
```

## Normalization and Storage

Always pass user input through `domains.Normalize(input)`. It converts Unicode domains to A-labels with the `x/net/idna` Lookup profile, strips schemes and paths, and rejects IP literals, ports, wildcards, single-label names, and bare public suffixes (`x/net/publicsuffix`). It returns the host and whether it is an apex.

The module defines a read `Store` (`Lookup`) and an optional `Writer` (`Save`). Persistence is the app's. `memstore` and the `domainstest` contract suite are provided for tests; run `domainstest` against your own store to check it.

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
- `resolver.Invalidate(host)` evicts a host immediately. On multi-node deployments, publish a `domains.changed` event on your bus and call `Invalidate(host)` on every node.

`resolver.Middleware(domains.WithNotFound(h))` serves `active` and `degraded` domains only and attaches the `Domain` to the request context. Read it downstream with `domains.FromContext(ctx)`.

## Verification and Lifecycle

`domains.Verifier` checks ownership and DNS routing before a custom domain serves traffic.

At claim time (`pending_dns -> verified`), the customer must publish `TXT _fletch-verify.<host> = <token>` (`domains.GenerateToken` makes the token). This ownership proof blocks subdomain takeover of dangling `CNAME` records.

| Domain type | Customer DNS records | Rules and edge cases |
| --- | --- | --- |
| Subdomain (`app.brand.com`) | `TXT _fletch-verify.app.brand.com = <token>`<br>`CNAME app.brand.com -> sites.platform.com` | Fallback: all `A`/`AAAA` answers must belong to allowed ingress IPs. |
| Apex (`brand.com`) | `TXT _fletch-verify.brand.com = <token>`<br>`A brand.com -> <ingress-ipv4>` | `CNAME` is invalid at the apex (RFC 1034). Add `AAAA` only if IPv6 ingress works end-to-end. |

Two DNS issues to call out in your tenant setup instructions:

- **Stray `AAAA` records:** ACME prefers IPv6. An old `AAAA` record pointed at another host fails verification with `aaaa_elsewhere`.
- **Proxied CDNs:** proxied mode (such as Cloudflare orange cloud) is not supported. Customers must use DNS-only.

`Verifier` also supports an optional HTTP probe at `/.well-known/fletch-domain/<token>`, served by `domains.WellKnownHandler(resolver)`.

Custom domains follow a fixed lifecycle:

1. `pending_dns -> verified`: ownership `TXT` and routing checks succeed. Domains left unverified in `pending_dns` for 14 days are deleted.
2. `verified -> active`: an HTTPS request to the host succeeds, so the ingress has a certificate (`Verifier.ProbeHTTPS`).
3. `active -> degraded`: 3 consecutive failed 6-hour rechecks move the domain to `degraded`. Traffic continues to serve. A passing recheck moves it back to `active`.
4. `degraded -> suspended`: after a 7-day grace period without recovery, traffic and TLS issuance stop.
5. `suspended -> verified`: the owner re-verifies; the ownership `TXT` is required again.

Rechecks of `active` and `degraded` domains look at routing only. `domains.Lifecycle` holds the thresholds (zero value: the defaults above). `Lifecycle.Advance(ctx, verifier, d, now)` runs the check a domain's state calls for and returns an `Outcome`: the new `Domain`, whether its state changed (publish `domains.changed`), and whether it expired (delete it). `Claimed`, `HTTPSReady`, and `Rechecked` apply one transition from a result you already have.

## On-Demand TLS Ask Endpoint

Mount `domains.AskHandler(resolver, opts...)` on a host-agnostic route at `/_fletch/tls/ask`, never inside a host group. It is the `ask` endpoint of Caddy's on-demand TLS: `GET /_fletch/tls/ask?domain=<name>`.

- `200` for `verified`, `active`, and `degraded` domains, plus any host allowed by `domains.WithAllowHost(fn)`.
- `403` when a guard fails.
- `404` for IP literals, invalid names, unknown domains, `pending_dns`, and `suspended`. Responses have no body.

Every configured guard must pass. With no guard the handler fails closed and answers `403`, unless `domains.WithInsecureNoGuard()` is set for local development:

- `domains.WithAskToken(token)`: constant-time check against the `X-Ship-Ask-Token` header.
- `domains.WithAskPeers(cidrs...)`: restricts callers to trusted proxy CIDRs.

`WithAllowHost` approves platform hosts alongside store-backed custom domains. It approves names, not callers, so it is not a guard.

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
