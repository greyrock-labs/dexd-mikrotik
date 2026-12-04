// Package technitium is a Technitium DNS Server HTTP API client for the A,
// CNAME and TXT records of one zone.
package technitium

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	appmetrics "github.com/greyrock-labs/dexd-technitium/internal/metrics"
)

// Comment marks records written by this controller. It is informational only.
const Comment = "dexd-technitium"

const (
	pathLogin  = "/api/user/login"
	pathList   = "/api/zones/records/get"
	pathAdd    = "/api/zones/records/add"
	pathUpdate = "/api/zones/records/update"
	pathDelete = "/api/zones/records/delete"
)

// Options configures a Client. Set either Token, or Username and Password.
type Options struct {
	BaseURL, Zone, Token, Username, Password, TXTPrefix string
	SkipTLSVerify, DryRun                               bool
	DefaultTTL                                          int           // seconds, 0 = omit
	Timeout                                             time.Duration // 0 -> 10s
}

// ServerInfo is what the startup probe learns about the server.
type ServerInfo struct{ Version string }

// Client talks to the Technitium HTTP API.
type Client struct {
	http *http.Client
	o    Options

	mu      sync.Mutex
	session string // token from login; unused when o.Token is set
}

// NewClient creates a Technitium client.
func NewClient(o Options) *Client {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	o.Zone = strings.TrimSuffix(strings.ToLower(o.Zone), ".")
	// Clone the default transport to keep proxy-from-environment and its
	// dial and TLS handshake timeouts.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: o.SkipTLSVerify} //nolint:gosec
	return &Client{
		http: &http.Client{Timeout: o.Timeout, Transport: transport},
		o:    o,
	}
}

// Probe checks connectivity, credentials and zone access: it logs in when
// using username and password, then lists the zone. Version is only known
// after a login.
func (c *Client) Probe(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	if c.o.Token == "" {
		c.mu.Lock()
		hasSession := c.session != ""
		c.mu.Unlock()
		if !hasSession {
			v, err := c.login(ctx)
			if err != nil {
				return ServerInfo{}, err
			}
			info.Version = v
		}
	}
	if _, err := c.list(ctx); err != nil {
		return ServerInfo{}, err
	}
	return info, nil
}

func (c *Client) list(ctx context.Context) ([]wireRecord, error) {
	form := url.Values{"domain": {c.o.Zone}, "zone": {c.o.Zone}, "listZone": {"true"}}
	var out listResponse
	if err := c.call(ctx, "list", pathList, form, &out); err != nil {
		return nil, err
	}
	return out.Records, nil
}

// login starts a session and returns the server version.
func (c *Client) login(ctx context.Context) (string, error) {
	form := url.Values{"user": {c.o.Username}, "pass": {c.o.Password}, "includeInfo": {"true"}}
	_, body, err := c.post(ctx, "login", pathLogin, form, "", false)
	if err != nil {
		return "", err
	}
	var lr loginResponse
	if err := json.Unmarshal(body, &lr); err != nil || lr.Token == "" {
		if err == nil {
			err = errors.New("response has no token")
		}
		return "", &DataError{Operation: "login", DataType: "response body", Err: err}
	}
	c.mu.Lock()
	c.session = lr.Token
	c.mu.Unlock()
	return lr.Info.Version, nil
}

// call performs an authenticated API call and decodes the envelope's
// response into out. With username and password auth, an invalid-token
// answer triggers one fresh login and one retry.
func (c *Client) call(ctx context.Context, op, path string, form url.Values, out any) error {
	for attempt := 0; ; attempt++ {
		token, err := c.token(ctx)
		if err != nil {
			return err
		}
		canRetry := c.o.Token == "" && attempt == 0
		env, _, err := c.post(ctx, op, path, form, token, canRetry)
		if err != nil {
			if IsInvalidToken(err) && canRetry {
				slog.Info("technitium session expired, logging in again")
				c.mu.Lock()
				if c.session == token {
					c.session = ""
				}
				c.mu.Unlock()
				continue
			}
			return err
		}
		if out != nil && len(env.Response) > 0 {
			if err := json.Unmarshal(env.Response, out); err != nil {
				appmetrics.IncProviderError("data")
				return &DataError{Operation: op, DataType: "response body", Err: err}
			}
		}
		return nil
	}
}

// token returns the static token, or the session token, logging in first
// when there is none.
func (c *Client) token(ctx context.Context) (string, error) {
	if c.o.Token != "" {
		return c.o.Token, nil
	}
	c.mu.Lock()
	tok := c.session
	c.mu.Unlock()
	if tok != "" {
		return tok, nil
	}
	if _, err := c.login(ctx); err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session, nil
}

// post sends one form-encoded POST and checks the HTTP status and the
// envelope status. It returns the envelope and the raw body. When
// retryInvalidToken is set, an invalid-token answer is not counted as a
// provider error, because the caller logs in again and retries.
func (c *Client) post(ctx context.Context, op, path string, form url.Values, token string, retryInvalidToken bool) (envelope, []byte, error) {
	start := time.Now()
	statusCode := 0
	errType := ""
	defer func() {
		appmetrics.ObserveProviderRequest(op, statusCode, time.Since(start), errType)
	}()

	fullURL := c.o.BaseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, strings.NewReader(form.Encode()))
	if err != nil {
		errType = "data"
		return envelope{}, nil, &DataError{Operation: "create request", DataType: "HTTP request", Err: err}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		errType = "network"
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return envelope{}, nil, &NetworkError{Operation: op, URL: fullURL, Err: err}
	}
	defer resp.Body.Close()
	statusCode = resp.StatusCode

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errType = "api"
		b, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		return envelope{}, nil, &APIError{Operation: op, URL: fullURL, StatusCode: resp.StatusCode, Message: string(b)}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		errType = "data"
		return envelope{}, nil, &DataError{Operation: "read", DataType: "response body", Err: err}
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		errType = "data"
		return envelope{}, nil, &DataError{Operation: op, DataType: "response body", Err: err}
	}
	if env.Status != statusOK {
		if env.Status != statusInvalidToken || !retryInvalidToken {
			errType = "api"
		}
		return envelope{}, nil, &APIError{
			Operation: op, URL: fullURL, StatusCode: resp.StatusCode,
			Status: env.Status, Message: env.ErrorMessage,
		}
	}
	return env, body, nil
}
