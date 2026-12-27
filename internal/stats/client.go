package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Transport errors are safe to report without exposing addresses, credentials,
// controller responses or close reasons. More specific errors match ErrIncompatible.
var (
	ErrInvalidAddress = errors.New("invalid controller address")
	ErrUnauthorized   = errors.New("controller authorization failed")
	ErrOffline        = errors.New("controller offline")
	ErrIncompatible   = errors.New("incompatible controller response")
	ErrInconsistent   = fmt.Errorf("%w: proxies changed during inspection", ErrIncompatible)
	ErrTooLarge       = fmt.Errorf("%w: size limit exceeded", ErrIncompatible)
)

const (
	maxFrameBytes = 16 << 20
	maxViewBytes  = 32 << 20
)

// NormalizeAddress returns the ws(s)://host:port origin used for uniqueness.
func NormalizeAddress(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.User != nil ||
		strings.ContainsAny(address, "?#%") || (u.Path != "" && u.Path != "/") {
		return "", ErrInvalidAddress
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", ErrInvalidAddress
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", ErrInvalidAddress
	}
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() {
			return "", ErrInvalidAddress
		}
		host = ip.Unmap().String()
	} else if ip, err := netip.ParseAddr(strings.TrimSuffix(host, ".")); err == nil {
		host = ip.String()
	} else if host = hostname(host); host == "" {
		return "", ErrInvalidAddress
	}
	return u.Scheme + "://" + net.JoinHostPort(host, strconv.FormatUint(n, 10)), nil
}

// Client can inspect identity concurrently with a connection stream.
type Client struct {
	origin       string
	header       http.Header
	http         *http.Client
	frameTimeout time.Duration
}

func NewClient(address, secret string) (*Client, error) {
	origin, err := NormalizeAddress(address)
	if err != nil {
		return nil, err
	}
	header := make(http.Header)
	if secret != "" {
		header.Set("Authorization", "Bearer "+secret)
	}
	return &Client{
		origin: origin,
		header: header,
		http: &http.Client{
			Transport:     &http.Transport{DisableKeepAlives: true}, // no proxy, default TLS verification
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       5 * time.Second, // coder/websocket applies this to the handshake only.
		},
		frameTimeout: 10 * time.Second,
	}, nil
}

func controllerError(ctx context.Context, resp *http.Response) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if resp == nil || resp.StatusCode >= 500 {
		return ErrOffline
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrUnauthorized
	}
	return ErrIncompatible
}

func readControllerData(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	if err != nil {
		return nil, controllerError(ctx, nil)
	}
	return data, ctx.Err()
}

// Stream delivers valid snapshots serially. Cancellation and errors from accept
// are returned unchanged; a break in the stream always ends this call.
func (c *Client) Stream(ctx context.Context, accept func(Frame) error) error {
	conn, resp, err := websocket.Dial(ctx, c.origin+"/connections?interval=2000", &websocket.DialOptions{
		HTTPClient: c.http, HTTPHeader: c.header,
	})
	if err != nil {
		return controllerError(ctx, resp)
	}
	defer conn.CloseNow()
	// Read one byte beyond the limit to distinguish oversize from a disconnect.
	conn.SetReadLimit(maxFrameBytes + 1)
	for {
		frame, err := c.readFrame(ctx, conn)
		if err != nil {
			return err
		}
		if err := accept(frame); err != nil {
			return err
		}
	}
}

func (c *Client) readFrame(ctx context.Context, conn *websocket.Conn) (Frame, error) {
	readCtx, cancel := context.WithTimeout(ctx, c.frameTimeout)
	defer cancel()
	kind, reader, err := conn.Reader(readCtx)
	if err != nil {
		return Frame{}, controllerError(ctx, nil)
	}
	if kind != websocket.MessageText {
		return Frame{}, ErrIncompatible
	}
	data, err := readControllerData(ctx, reader, maxFrameBytes)
	if err != nil {
		return Frame{}, err
	}
	frame, err := DecodeFrame(data, time.Now())
	if err != nil {
		return Frame{}, ErrIncompatible
	}
	return frame, ctx.Err()
}

// Test validates exactly one snapshot, independent of identity API availability.
func (c *Client) Test(ctx context.Context) error {
	done := errors.New("received test frame")
	err := c.Stream(ctx, func(Frame) error { return done })
	if err == done {
		return nil
	}
	return err
}

func (c *Client) get(ctx context.Context, path string, view any) error {
	data, err := c.getData(ctx, path, maxViewBytes)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, view) != nil {
		return ErrIncompatible
	}
	return ctx.Err()
}

func (c *Client) getData(ctx context.Context, path string, limit int64) ([]byte, error) {
	endpoint := "http" + strings.TrimPrefix(c.origin, "ws") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrInvalidAddress
	}
	req.Header = c.header.Clone()
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, controllerError(ctx, nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, controllerError(ctx, resp)
	}
	if resp.ContentLength > limit {
		return nil, ErrTooLarge
	}
	return readControllerData(ctx, resp.Body, limit)
}

func (c *Client) proxies(ctx context.Context) (ProxyView, error) {
	var p ProxyView
	if err := c.get(ctx, "/proxies", &p); err != nil {
		return ProxyView{}, err
	}
	if p.Proxies == nil {
		return ProxyView{}, ErrIncompatible
	}
	for name, info := range p.Proxies {
		if name == "" || info.Type == "" {
			return ProxyView{}, ErrIncompatible
		}
	}
	return p, nil
}

// Inspect returns nil Rules for a partial inspection and non-nil (possibly
// empty) Rules for a full one. Never publish a partially validated pair.
func (c *Client) Inspect(ctx context.Context, full bool) (ProxyView, RuleView, error) {
	p, err := c.proxies(ctx)
	if err != nil || !full {
		return p, RuleView{}, err
	}
	var r RuleView
	if err := c.get(ctx, "/rules", &r); err != nil {
		return ProxyView{}, RuleView{}, err
	}
	if r.Rules == nil {
		return ProxyView{}, RuleView{}, ErrIncompatible
	}
	for _, rule := range r.Rules {
		if rule.Type == "" || rule.Proxy == "" {
			return ProxyView{}, RuleView{}, ErrIncompatible
		}
	}
	after, err := c.proxies(ctx)
	if err != nil {
		return ProxyView{}, RuleView{}, err
	}
	// ProxyView contains only named nodes and observable group structure,
	// including the marker, not selection, latency, or other dynamic fields.
	if !reflect.DeepEqual(p, after) {
		return ProxyView{}, RuleView{}, ErrInconsistent
	}
	return p, r, nil
}
