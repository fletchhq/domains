---
name: domains
description: "Use when adding customer-owned custom domains, verifying their DNS, or wiring on-demand TLS with github.com/fletchhq/domains."
---

# Domains

Read when a change attaches customer domains at runtime or touches `github.com/fletchhq/domains`. Full guide: `docs/domains.md`.

## Rules

- Standalone module: `go get github.com/fletchhq/domains`. It needs only `golang.org/x/net`; do not add a Fletch dependency.
- Pass every user-typed host through `domains.Normalize`. Never compare raw input.
- Implement `domains.Store` (and `Writer` for jobs) over the app's database; check it with `domainstest`. Use `memstore` in tests.
- Serve with `domains.NewResolver(store)` and `resolver.Middleware()`; read the domain downstream with `domains.FromContext(ctx)`. Only `active` and `degraded` domains serve.
- Call `resolver.Invalidate(host)` when a domain changes, on every node.
- Verify ownership with `Verifier`: `TXT _fletch-verify.<host>` is required before `verified`. Never skip it for subdomains; it blocks CNAME takeover.
- Drive state with `Lifecycle.Advance(ctx, verifier, d, now)`: save the new `Domain`, publish a change when the state changed, delete it when expired.
- Mount `domains.AskHandler(resolver, ...)` on a host-agnostic route (`/_fletch/tls/ask`), never inside a host group, and always with `WithAskToken` or `WithAskPeers`. `WithInsecureNoGuard` is for local dev only.
- Local dev: wrap the store with `domains.DevAlwaysVerified`; never in production.

## Done when

- [ ] `GOWORK=off CGO_ENABLED=0 go test -race ./...` passes.
- [ ] Every host input goes through `Normalize`.
- [ ] The ask endpoint is guarded and not inside a host group.
- [ ] `Invalidate` is called on every node when a domain changes.
