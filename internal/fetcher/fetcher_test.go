package fetcher

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsPublicIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "::1", "fc00::1", "fe80::1", "::ffff:127.0.0.1",
	}
	for _, s := range blocked {
		if isPublicIP(net.ParseIP(s)) {
			t.Errorf("%s must be blocked", s)
		}
	}

	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"}
	for _, s := range allowed {
		if !isPublicIP(net.ParseIP(s)) {
			t.Errorf("%s must be allowed", s)
		}
	}
}

func TestFetchBlocksLocalhost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("internal secret"))
	}))
	defer server.Close()

	_, err := New().Fetch(context.Background(), server.URL)
	if !errors.Is(err, errBlockedAddress) {
		t.Fatalf("expected blocked address error, got %v", err)
	}
}

func TestFetchExtractsArticle(t *testing.T) {
	html := `<html><head><title>Caching in Go</title></head><body>
		<nav>Home | About | Login</nav>
		<article><h1>Caching in Go</h1>
		<p>Caching keeps hot data in memory so repeated requests do not hit the database every time.
		A good cache needs an eviction policy, such as LRU, and a clear invalidation strategy.</p>
		<p>Кэширование хранит горячие данные в памяти, чтобы повторные запросы не обращались к базе данных.</p>
		</article><footer>Copyright</footer></body></html>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(html))
	}))
	defer server.Close()

	f := New()
	f.allowPrivateIPs = true

	page, err := f.Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if page.Title != "Caching in Go" {
		t.Errorf("title = %q", page.Title)
	}
	if !strings.Contains(page.Text, "eviction policy") || !strings.Contains(page.Text, "Кэширование") {
		t.Errorf("article text missing: %q", page.Text)
	}
}

func TestFetchSkipsBinaryContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	f := New()
	f.allowPrivateIPs = true

	page, err := f.Fetch(context.Background(), server.URL)
	if err != nil || page.Text != "" {
		t.Fatalf("expected empty page and no error, got %+v, %v", page, err)
	}
}

func TestFetchRejectsNonHTTPScheme(t *testing.T) {
	_, err := New().Fetch(context.Background(), "file:///etc/passwd")
	if err == nil {
		t.Fatal("expected error for file:// url")
	}
}

func TestFetchStatusPermanentOrRetryable(t *testing.T) {
	cases := map[int]bool{
		http.StatusNotFound:            true,
		http.StatusForbidden:           true,
		http.StatusGone:                true,
		http.StatusUnauthorized:        true,
		http.StatusRequestTimeout:      false,
		http.StatusTooManyRequests:     false,
		http.StatusInternalServerError: false,
		http.StatusServiceUnavailable:  false,
	}

	for status, wantPermanent := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))

		f := New()
		f.allowPrivateIPs = true
		_, err := f.Fetch(context.Background(), server.URL)
		server.Close()

		if err == nil {
			t.Errorf("status %d: expected an error", status)
			continue
		}
		if got := errors.Is(err, ErrPermanent); got != wantPermanent {
			t.Errorf("status %d: permanent = %t, want %t (err: %v)", status, got, wantPermanent, err)
		}
	}
}

func TestFetchBlockedAndBadURLArePermanent(t *testing.T) {
	_, err := New().Fetch(context.Background(), "http://127.0.0.1:1/")
	if !errors.Is(err, ErrPermanent) || !errors.Is(err, errBlockedAddress) {
		t.Errorf("blocked address should be permanent, got %v", err)
	}

	_, err = New().Fetch(context.Background(), "ftp://example.com/file")
	if !errors.Is(err, ErrPermanent) {
		t.Errorf("unsupported scheme should be permanent, got %v", err)
	}
}
