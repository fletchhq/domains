# domains

Customer-owned domains for Go services: normalization, a cached resolver and middleware, DNS ownership and routing verification, a lifecycle state machine, and an on-demand TLS ask endpoint for Caddy.

```go
import "github.com/fletchhq/domains"

resolver := domains.NewResolver(store)

mux.Handle("/_fletch/tls/ask", domains.AskHandler(resolver, domains.WithAskToken(token)))
handler := resolver.Middleware()(app)
```

- Standalone: pure Go, `CGO_ENABLED=0`, depends only on `golang.org/x/net`. It works with any `net/http` router and is the custom-domain layer of [Fletch](https://github.com/fletchhq/fletch).
- `Normalize` turns user input into a canonical A-label host and rejects IPs, ports, wildcards, and bare public suffixes.
- `Resolver` caches positive and negative lookups in bounded LRUs and coalesces misses.
- `Verifier` and `Lifecycle` check the `_fletch-verify` TXT proof and DNS routing and move a domain through `pending_dns`, `verified`, `active`, `degraded`, and `suspended`.
- `AskHandler` answers Caddy's on-demand TLS check and fails closed without a guard.
- `memstore` and `domainstest` give you an in-memory store and a contract suite for your own `Store`.

See [docs/domains.md](docs/domains.md) for the guide, [skills/domains/SKILL.md](skills/domains/SKILL.md) for agent guidance, and [examples/multisite](examples/multisite) for a full Fletch app.

## Development

```sh
GOWORK=off CGO_ENABLED=0 go test -race ./...
scripts/lint.sh   # golangci-lint v2.15.0
```

## Docs & agent skills

When `github.com/fletchhq/domains` is in a Fletch app's `go.mod`, `fletch ax sync` and `fletch docs` automatically discover and sync its `docs/` and `skills/`.

## License

MIT or Apache-2.0, at your option. See `LICENSE-MIT` and `LICENSE-APACHE`.
