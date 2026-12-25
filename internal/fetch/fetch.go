// Package fetch downloads remote documents with limits. Links carry
// credentials, so its errors never contain any part of a URL.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

const (
	DefaultTimeout  = 30 * time.Second
	DefaultMaxBytes = 10 << 20
	maxRedirects    = 5
)

type Request struct {
	URL       string
	UserAgent string
	Proxy     string // empty: connect directly, ignoring environment proxies
	Timeout   time.Duration
	MaxBytes  int64
}

type Response struct {
	Body   []byte
	Header http.Header
}

var errRedirect = errors.New("重定向次数过多，或指向了不支持的地址")

// CheckURL accepts absolute http and https links.
func CheckURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("链接格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("链接必须以 http:// 或 https:// 开头")
	}
	if u.Host == "" {
		return errors.New("链接缺少域名")
	}
	return nil
}

// CheckProxy accepts an empty string or an http, https or socks5 address.
func CheckProxy(s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h" {
		return errors.New("代理地址应类似 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080")
	}
	return nil
}

func Get(ctx context.Context, r Request) (Response, error) {
	if err := CheckURL(r.URL); err != nil {
		return Response{}, err
	}
	if err := CheckProxy(r.Proxy); err != nil {
		return Response{}, err
	}
	if r.Timeout <= 0 {
		r.Timeout = DefaultTimeout
	}
	if r.MaxBytes <= 0 {
		r.MaxBytes = DefaultMaxBytes
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	transport := &http.Transport{ForceAttemptHTTP2: true, DisableKeepAlives: true}
	if r.Proxy != "" {
		p, _ := url.Parse(r.Proxy)
		transport.Proxy = http.ProxyURL(p)
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects || CheckURL(req.URL.String()) != nil {
			return errRedirect
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return Response{}, errors.New("链接格式不正确")
	}
	req.Header.Set("User-Agent", r.UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, describe(err, r.Proxy != "")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Response{}, fmt.Errorf("服务器返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.MaxBytes+1))
	if err != nil {
		return Response{}, describe(err, r.Proxy != "")
	}
	if int64(len(body)) > r.MaxBytes {
		return Response{}, errors.New("内容过大，已放弃下载")
	}
	return Response{Body: body, Header: resp.Header}, nil
}

// describe maps an error to a fixed message, because the original text usually
// repeats the URL, host or address.
func describe(err error, proxied bool) error {
	var netErr net.Error
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	switch {
	case errors.Is(err, errRedirect):
		return errRedirect
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return errors.New("连接超时")
	case errors.Is(err, context.Canceled):
		return errors.New("更新已取消")
	case errors.As(err, &certErr), errors.As(err, &unknownCA):
		return errors.New("服务器证书无效")
	case errors.As(err, &dnsErr):
		return errors.New("域名解析失败")
	case proxied:
		return errors.New("连接失败，请检查出站代理是否可用")
	}
	return errors.New("连接失败")
}
