package domains

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"
)

// AskServer serves TLS issuance decisions on a private loopback listener.
// Create it with ListenAsk. Use Shutdown to drain requests and Wait to
// observe listener failures.
type AskServer struct {
	server *http.Server
	addr   net.Addr
	done   chan struct{}
	err    error
}

// ListenAsk binds a numeric loopback address with a nonzero port and starts
// serving GET requests at exactly path. Configuration and bind errors are
// returned before startup. Only direct peers 127.0.0.1 and ::1 presenting
// token in AskTokenHeader are trusted. Use a random secret of at least 32
// visible ASCII characters, excluding commas.
func ListenAsk(addr, path, token string, resolver *Resolver) (*AskServer, error) {
	return listenAsk(addr, path, token, resolver, net.Listen)
}

func listenAsk(addr, route, token string, resolver *Resolver, listen func(string, string) (net.Listener, error)) (*AskServer, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsLoopback() || ap.Addr().Zone() != "" || ap.Port() == 0 {
		return nil, errors.New("domains: ask requires a numeric loopback address and nonzero port")
	}
	if resolver == nil || resolver.store == nil {
		return nil, errors.New("domains: ask requires a resolver with a store")
	}
	if !strings.HasPrefix(route, "/") || path.Clean(route) != route || (&url.URL{Path: route}).EscapedPath() != route {
		return nil, errors.New("domains: ask requires a clean absolute path without escapes")
	}
	if len(token) < 32 || strings.ContainsFunc(token, func(c rune) bool { return c < '!' || c > '~' || c == ',' }) {
		return nil, errors.New("domains: ask requires at least 32 visible ASCII characters without commas")
	}
	ln, err := listen("tcp", ap.String())
	if err != nil {
		return nil, err
	}
	bound, err := netip.ParseAddrPort(ln.Addr().String())
	if err != nil || !bound.Addr().IsLoopback() || bound.Addr().Zone() != "" || bound.Port() != ap.Port() || bound.Addr().Unmap() != ap.Addr().Unmap() {
		_ = ln.Close()
		return nil, errors.New("domains: ask listener does not match loopback address")
	}
	srv := &http.Server{
		Handler:                      loopbackAsk(route, token, resolver),
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            3 * time.Second,
		ReadTimeout:                  3 * time.Second,
		WriteTimeout:                 5 * time.Second,
		IdleTimeout:                  10 * time.Second,
		MaxHeaderBytes:               8 << 10,
		// Malformed requests and panics can include secrets in the default log.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	s := &AskServer{server: srv, addr: ln.Addr(), done: make(chan struct{})}
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = err
		}
		close(s.done)
	}()
	return s, nil
}

func loopbackAsk(route, token string, resolver *Resolver) http.Handler {
	ask := AskHandler(resolver, WithAskToken(token), WithAskPeers("127.0.0.1/32", "::1/128"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != route {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		keys := r.Header.Values(AskTokenHeader)
		if len(keys) != 1 || strings.Contains(keys[0], ",") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 1 || len(q["domain"]) != 1 || strings.Contains(r.URL.RawQuery, "&") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		host := q.Get("domain")
		if h, ok := askHost(host); !ok || !strings.Contains(h, ".") || strings.ContainsFunc(host, func(c rune) bool { return c > 127 }) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ask.ServeHTTP(w, r)
	})
}

// Addr returns the bound listener address.
func (s *AskServer) Addr() net.Addr { return s.addr }

// Shutdown stops accepting requests and waits for active requests to finish
// or ctx to expire. It is safe to call repeatedly or concurrently.
func (s *AskServer) Shutdown(ctx context.Context) error {
	if err := s.server.Shutdown(ctx); err != nil {
		return err
	}
	// Shutdown can run before Serve registers the listener.
	<-s.done
	return nil
}

// Wait blocks until the serve loop exits and returns its error, or nil for
// normal shutdown. It does not wait for active requests to drain.
func (s *AskServer) Wait() error {
	<-s.done
	return s.err
}
