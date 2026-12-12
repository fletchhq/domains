package domains

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const askSecret = "12345678901234567890123456789012"

func TestListenAskRejectsConfig(t *testing.T) {
	const addr = "127.0.0.1:5455"
	r := NewResolver(askStore())
	reject := func(a, p, key string, resolver *Resolver) {
		t.Helper()
		s, err := listenAsk(a, p, key, resolver, func(string, string) (net.Listener, error) {
			t.Fatal("bound before validating configuration")
			return nil, nil
		})
		if s != nil || err == nil || strings.Contains(err.Error(), askSecret[:30]) {
			t.Errorf("unexpected result: %v, %v", s, err)
		}
	}
	for _, a := range []string{"", ":5455", "0.0.0.0:5455", "[::]:5455", "localhost:5455", "192.0.2.1:5455", "[::1%lo0]:5455", "127.0.0.1:0", "127.0.0.1:http"} {
		reject(a, "/ask", askSecret, r)
	}
	for _, p := range []string{"", "ask", "/ask/", "//ask", "/./ask", "/a/../ask", "/ask?x", "/ask#x", "/a%73k", "/a sk", "/a\\sk"} {
		reject(addr, p, askSecret, r)
	}
	for _, key := range []string{"", askSecret[:31], askSecret + " ", askSecret + ",", askSecret + "\n", askSecret + "é", askSecret + "\x7f"} {
		reject(addr, "/ask", key, r)
	}
	reject(addr, "/ask", askSecret, nil)
	reject(addr, "/ask", askSecret, NewResolver(nil))
}

func TestAskServerGuards(t *testing.T) {
	store := askStore()
	h := loopbackAsk("/ask", askSecret, NewResolver(store))
	const target = "/ask?domain=shop.brand.com"
	for _, c := range []struct {
		method, target, remote string
		tokens                 []string
		want                   int
	}{
		{"HEAD", target, "", []string{askSecret}, 404},
		{"POST", target, "", []string{askSecret}, 404},
		{"GET", "/a%73k?domain=shop.brand.com", "", []string{askSecret}, 404},
		{"GET", "/ask/?domain=shop.brand.com", "", []string{askSecret}, 404},
		{"GET", target, "192.0.2.1:8", []string{askSecret}, 403},
		{"GET", target, "127.0.0.2:8", []string{askSecret}, 403},
		{"GET", target, "", nil, 403},
		{"GET", target, "", []string{askSecret + "x"}, 403},
		{"GET", target, "", []string{askSecret, askSecret}, 403},
		{"GET", target, "", []string{askSecret + ",other"}, 403},
	} {
		req := httptest.NewRequest(c.method, c.target, nil)
		req.RemoteAddr = "127.0.0.1:8"
		if c.remote != "" {
			req.RemoteAddr = c.remote
		}
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		for _, token := range c.tokens {
			req.Header.Add(AskTokenHeader, token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want || rec.Body.Len() != 0 {
			t.Errorf("%s %s remote %s: got %d, want empty %d", c.method, c.target, c.remote, rec.Code, c.want)
		}
	}
	for _, q := range []string{
		"",
		"name=shop.brand.com",
		"domain=",
		"domain=shop.brand.com&domain=other.net",
		"domain=shop.brand.com&x=1",
		"domain=shop.brand.com&bad=%zz",
		"domain=shop.brand.com&",
		"domain=shop.brand.com;",
		"domain=shop.brand.com%3A443",
		"domain=127.0.0.1",
		"domain=localhost",
		"domain=localhost.",
		"domain=SHOP.%E2%84%AAom",
		"domain=https://shop.brand.com",
	} {
		req := httptest.NewRequest("GET", "/ask?"+q, nil)
		req.RemoteAddr = "127.0.0.1:8"
		req.Header.Set(AskTokenHeader, askSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 404 || rec.Body.Len() != 0 {
			t.Errorf("%s: got %d, want empty 404", q, rec.Code)
		}
	}
	if n := store.total.Load(); n != 0 {
		t.Fatalf("%d rejected requests reached store", n)
	}
	store.err = errors.New("offline")
	req := httptest.NewRequest("GET", target, nil)
	req.RemoteAddr = "[::1]:8"
	req.Header.Set(AskTokenHeader, askSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 503 || rec.Body.Len() != 0 {
		t.Fatalf("store failure: %v", rec)
	}
}

type wrongAddr struct{ net.Listener }

func (wrongAddr) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4zero, Port: 5455} }

func TestAskServerListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	r := NewResolver(askStore())
	if _, err := ListenAsk(ln.Addr().String(), "/ask", askSecret, r); err == nil {
		t.Fatal("bind conflict ignored")
	}
	if _, err := listenAsk(ln.Addr().String(), "/ask", askSecret, r, func(string, string) (net.Listener, error) { return wrongAddr{ln}, nil }); err == nil {
		t.Fatal("accepted wildcard listener")
	}
	if err := ln.Close(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("listener not closed: %v", err)
	}
}

func startAsk(t *testing.T, ip string, store Store) (*AskServer, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		if ip == "::1" {
			t.Skipf("no IPv6 loopback: %v", err)
		}
		t.Fatal(err)
	}
	s, err := listenAsk(ln.Addr().String(), "/ask", askSecret, NewResolver(store), func(string, string) (net.Listener, error) { return ln, nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return s, ln
}

func requestAsk(t *testing.T, s *AskServer, host string, want int) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+s.Addr().String()+"/ask?domain="+host, nil)
	if err != nil {
		t.Error(err)
		return
	}
	req.Header.Set(AskTokenHeader, askSecret)
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Error(err)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || len(body) != 0 || resp.StatusCode != want {
		t.Errorf("%s: %d %q %v, want empty %d", host, resp.StatusCode, body, err, want)
	}
}

func TestAskServerLoopback(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1"} {
		t.Run(ip, func(t *testing.T) {
			s, _ := startAsk(t, ip, askStore())
			for host, want := range map[string]int{"ready.brand.com": 200, "SHOP.brand.com.": 200, "slow.brand.com": 200, "off.brand.com": 404, "new.brand.com": 404, "unknown.brand.com": 404} {
				requestAsk(t, s, host, want)
			}
			if err := s.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := s.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAskServerServeFailure(t *testing.T) {
	s, ln := startAsk(t, "127.0.0.1", askStore())
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("wait: %v", err)
	}
}

type drainingStore struct{ entered, release chan struct{} }

func (d drainingStore) Lookup(_ context.Context, h string) (Domain, error) {
	d.entered <- struct{}{}
	<-d.release
	return Domain{Host: h, State: StateActive}, nil
}

func TestAskServerDrain(t *testing.T) {
	d := drainingStore{make(chan struct{}, 2), make(chan struct{})}
	s, _ := startAsk(t, "127.0.0.1", d)
	var wg sync.WaitGroup
	for _, h := range []string{"a.brand.com", "b.brand.com"} {
		wg.Go(func() { requestAsk(t, s, h, 200) })
	}
	for range 2 {
		select {
		case <-d.entered:
		case <-time.After(5 * time.Second):
			close(d.release)
			t.Fatal("requests did not reach store")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		wg.Go(func() {
			if err := s.Shutdown(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	if err := s.Wait(); err != nil {
		t.Error(err)
	}
	close(d.release)
	wg.Wait()
}
