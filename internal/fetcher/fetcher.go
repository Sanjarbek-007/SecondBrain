// Package fetcher downloads web pages that users save and extracts their readable text.
//
// Users can send any URL, so this is a server-side request forgery (SSRF) risk:
// someone could send http://127.0.0.1:5432 or http://169.254.169.254/ (cloud metadata)
// and make our server talk to internal services. To prevent that, every connection is
// checked at dial time, after DNS resolution, so the check also covers redirects and
// DNS names that point to private addresses.
package fetcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
)

const (
	maxBodyBytes    = 5 << 20 // 5 MB of HTML is plenty for an article
	maxTextRunes    = 200_000 // cap stored text so one huge page cannot blow up LLM/embedding costs
	maxRedirects    = 5
	requestTimeout  = 30 * time.Second
	userAgentHeader = "Mozilla/5.0 (compatible; SecondBrainBot/0.1; link preview)"
)

var errBlockedAddress = errors.New("address is not allowed")

// ErrPermanent marks fetch errors that will not go away by retrying:
// the page does not exist or is forbidden (most 4xx), the URL is invalid, or the address is blocked.
// The worker saves the item without page text right away instead of retrying.
// Timeouts, network errors, 5xx, 408 and 429 are not permanent and are retried.
var ErrPermanent = errors.New("permanent fetch error")

// cgnatRange is 100.64.0.0/10 (carrier-grade NAT), not covered by net.IP.IsPrivate.
var cgnatRange = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

var manyBlankLines = regexp.MustCompile(`\n{3,}`)

type Page struct {
	Title string
	Text  string
}

type Fetcher struct {
	client *http.Client

	// allowPrivateIPs disables the SSRF check. Only tests set it (httptest listens on 127.0.0.1).
	allowPrivateIPs bool
}

func New() (f *Fetcher) {
	f = &Fetcher{}

	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Control runs for every connection with the already-resolved IP.
		Control: func(network, address string, _ syscall.RawConn) (err error) {
			if f.allowPrivateIPs {
				return nil
			}

			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if !isPublicIP(ip) {
				err = fmt.Errorf("%w: %s", errBlockedAddress, host)
				return err
			}

			return nil
		},
	}

	transport := &http.Transport{
		Proxy:                 nil, // never route user URLs through an environment proxy
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       60 * time.Second,
	}

	f.client = &http.Client{
		Timeout:   requestTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) (err error) {
			if len(via) >= maxRedirects {
				err = fmt.Errorf("too many redirects")
				return err
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				err = fmt.Errorf("redirect to unsupported scheme %q", req.URL.Scheme)
				return err
			}

			return nil
		},
	}

	return f
}

// Fetch downloads rawURL and returns its readable text.
// For content that is not HTML or plain text (images, PDFs, video) it returns an empty page
// and no error: there is nothing to extract, and retrying will not change that.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (page Page, err error) {
	pageURL, err := url.Parse(rawURL)
	if err != nil {
		err = fmt.Errorf("%w: parse url: %w", ErrPermanent, err)
		return page, err
	}
	if pageURL.Scheme != "http" && pageURL.Scheme != "https" {
		err = fmt.Errorf("%w: unsupported url scheme %q", ErrPermanent, pageURL.Scheme)
		return page, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL.String(), nil)
	if err != nil {
		err = fmt.Errorf("build request: %w", err)
		return page, err
	}
	req.Header.Set("User-Agent", userAgentHeader)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")

	resp, err := f.client.Do(req)
	if err != nil {
		if errors.Is(err, errBlockedAddress) {
			err = fmt.Errorf("%w: fetch page: %w", ErrPermanent, err)
			return page, err
		}
		err = fmt.Errorf("fetch page: %w", err)
		return page, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if isPermanentStatus(resp.StatusCode) {
			err = fmt.Errorf("%w: fetch page: status %d", ErrPermanent, resp.StatusCode)
			return page, err
		}
		err = fmt.Errorf("fetch page: unexpected status %d", resp.StatusCode)
		return page, err
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	isHTML := mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == ""
	isPlainText := mediaType == "text/plain" || mediaType == "text/markdown"
	if !isHTML && !isPlainText {
		return page, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		err = fmt.Errorf("read page body: %w", err)
		return page, err
	}

	if isPlainText {
		page.Text = cleanText(string(body))
		return page, nil
	}

	// resp.Request.URL is the final URL after redirects, used to resolve relative links.
	article, err := readability.FromReader(bytes.NewReader(body), resp.Request.URL)
	if err != nil {
		err = fmt.Errorf("extract article: %w", err)
		return page, err
	}

	var text strings.Builder
	if article.Node != nil {
		err = article.RenderText(&text)
		if err != nil {
			err = fmt.Errorf("render article text: %w", err)
			return page, err
		}
	}

	page.Title = strings.TrimSpace(article.Title())
	page.Text = cleanText(text.String())

	return page, nil
}

// isPermanentStatus reports whether retrying a request that got this status is pointless.
// 4xx means "your request is wrong" (not found, gone, forbidden, needs login), except
// 408 Request Timeout and 429 Too Many Requests, which are worth trying again later.
func isPermanentStatus(status int) (permanent bool) {
	if status == http.StatusRequestTimeout || status == http.StatusTooManyRequests {
		return false
	}

	return status >= 400 && status <= 499
}

// isPublicIP reports whether ip is a normal internet address we may connect to.
func isPublicIP(ip net.IP) (ok bool) {
	if ip == nil {
		return false
	}
	if !ip.IsGlobalUnicast() { // rejects loopback, link-local, multicast, unspecified
		return false
	}
	if ip.IsPrivate() { // 10/8, 172.16/12, 192.168/16, fc00::/7
		return false
	}
	if cgnatRange.Contains(ip) {
		return false
	}

	return true
}

func cleanText(s string) (cleaned string) {
	cleaned = strings.ReplaceAll(s, "\r\n", "\n")
	cleaned = manyBlankLines.ReplaceAllString(cleaned, "\n\n")
	cleaned = strings.TrimSpace(cleaned)

	runes := []rune(cleaned)
	if len(runes) > maxTextRunes {
		cleaned = string(runes[:maxTextRunes])
	}

	return cleaned
}
