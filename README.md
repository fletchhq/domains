# domains

Customer-owned domains for Go services: normalization, a cached resolver and middleware, DNS ownership and routing verification, a lifecycle state machine, and an on-demand TLS ask endpoint for Caddy.

```go
import "fletch.page/domains"

resolver := domains.NewResolver(store)

handler := resolver.Middleware()(app)

// Keep issuance decisions off the public router.
ask, err := domains.ListenAsk("127.0.0.1:5455", "/_fletch/tls/ask", token, resolver)
if err != nil {
    return err
}
```

- Standalone: pure Go, `CGO_ENABLED=0`, depends only on `golang.org/x/net`. It works with any `net/http` router and is the custom-domain layer of [Fletch](https://github.com/fletchhq/fletch).
- `NewClaim` normalizes the host and generates a fresh token. Reserve the host atomically in your store, then show the tenant the record from `Verifier.OwnershipTXT`.
- `Resolver` caches positive and negative lookups in bounded LRUs and coalesces misses.
- `Verifier` and `Lifecycle` check the `_fletch-verify` TXT proof and DNS routing and move a domain through `pending_dns`, `verified`, `active`, `degraded`, and `suspended`.
- `ListenAsk` requires a random shared secret (at least 32 visible ASCII characters, no commas). Monitor `ask.Wait()` and call `ask.Shutdown(ctx)` on exit. The [guide](docs/domains.md#on-demand-tls-ask-endpoint) shows both hooks.
- `memstore` and `domainstest` give you an in-memory store and a contract suite for your own `Store`.

See [docs/domains.md](docs/domains.md) for the guide, [skills/domains/SKILL.md](skills/domains/SKILL.md) for agent guidance, and [examples/multisite](examples/multisite) for a full Fletch app.

## Development

```sh
GOWORK=off CGO_ENABLED=0 go test ./...
GOWORK=off CGO_ENABLED=1 go test -race ./...
scripts/lint.sh   # golangci-lint v2.15.0
```

## Docs & agent skills

When `fletch.page/domains` is in a Fletch app's `go.mod`, `fletch ax sync` and `fletch docs` automatically discover and sync its `docs/` and `skills/`.

## License

MIT or Apache-2.0, at your option. See `LICENSE-MIT` and `LICENSE-APACHE`.
