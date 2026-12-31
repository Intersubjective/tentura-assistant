// Package tentura provides a public-client OAuth flow and an authenticated MCP
// transport for one fixed Tentura HTTPS origin. It stores no tokens and never
// follows redirects, discovers endpoints, or automatically refreshes or retries
// tool calls.
package tentura

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Intersubjective/tentura-assistant/internal/httpx"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	Scopes        = "tentura.read discussions.read requests.write people.write profile.write field.write admission.write trust.write discussions.write"
	legacyVersion = "2025-11-25"
	maxTokenBytes = 64 << 10
)

// ErrUnauthorized signals an HTTP 401. Callers may explicitly refresh a stored
// token or start a new authorization flow; no operation is retried for them.
var ErrUnauthorized = errors.New("tentura: unauthorized")

var (
	errConfig = errors.New("tentura: invalid client configuration")
	errInput  = errors.New("tentura: invalid request input")
	errOAuth  = errors.New("tentura: OAuth request failed")
	errToken  = errors.New("tentura: invalid token response")
	errMCP    = errors.New("tentura: MCP request failed")
	errResult = errors.New("tentura: invalid tool result")
)

// Token is an OAuth token pair. Persist rotated refresh tokens after Refresh.
// Tokens are credentials: do not log them.
type Token struct {
	Access  string
	Refresh string
	Expires time.Time
}

// Client is safe for concurrent calls. Each Call owns its SDK connection so
// bearer tokens and MCP session state cannot cross between callers.
type Client struct {
	origin      string
	clientID    string
	redirectURI string
	http        *http.Client
}

// New configures fixed OAuth endpoints and the /mcp resource. The origin must
// be HTTPS with no credentials, path (other than /), query, or fragment. clientID
// must be a pre-registered HTTPS Client ID Metadata Document URL; New does not
// register it or fetch metadata. redirectURI must exactly match its registration,
// and must use HTTPS or an HTTP loopback IP address for a native application.
func New(origin, clientID, redirectURI string) (*Client, error) {
	u, ok := originURL(origin)
	if !ok {
		return nil, errConfig
	}
	id, ok := absoluteURL(clientID)
	if !ok || id.Scheme != "https" {
		return nil, errConfig
	}
	if !validRedirect(redirectURI) {
		return nil, errConfig
	}
	return &Client{origin: "https://" + u.Host, clientID: clientID, redirectURI: redirectURI, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func originURL(raw string) (*url.URL, bool) {
	u, ok := absoluteURL(raw)
	if !ok || u.Scheme != "https" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery {
		return nil, false
	}
	return u, true
}

func validRedirect(raw string) bool {
	u, ok := absoluteURL(raw)
	if !ok {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && ip != nil && ip.IsLoopback()
}

func absoluteURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") {
		return nil, false
	}
	if !httpx.ValidPort(u.Port()) {
		return nil, false
	}
	return u, true
}

// Authorize builds the consent URL with S256 PKCE and the supported scopes.
// It returns an empty string for an empty state or invalid PKCE verifier.
// The caller must generate an unpredictable state and a fresh random verifier
// (43–128 RFC 7636 characters), bind both to the user's pending login, and
// validate the callback state and issuer before passing its code to Exchange.
func (c *Client) Authorize(state, verifier string) string {
	if state == "" || !validVerifier(verifier) {
		return ""
	}
	challenge := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {c.clientID}, "redirect_uri": {c.redirectURI},
		"state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"}, "resource": {c.origin + "/mcp"}, "scope": {Scopes},
	}
	return c.origin + "/oauth/authorize?" + q.Encode()
}

func validVerifier(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	return validCredentialChars(s, "-._~")
}

// Exchange redeems a code once using the pending login's PKCE verifier. The
// resource is bound to this client's /mcp endpoint, never to callback input.
func (c *Client) Exchange(ctx context.Context, code, verifier string) (Token, error) {
	if code == "" || !validVerifier(verifier) {
		return Token{}, errInput
	}
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {c.redirectURI}})
}

// Refresh explicitly obtains a new token pair for offline use. Tentura always
// issues refresh tokens; it does not require an offline_access scope. Persist
// the returned rotated refresh token before discarding the previous one.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Token, error) {
	if refreshToken == "" {
		return Token{}, errInput
	}
	return c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (c *Client) token(ctx context.Context, form url.Values) (Token, error) {
	form.Set("resource", c.origin+"/mcp")
	resp, err := c.postForm(ctx, "/oauth/token", form)
	if err != nil {
		return Token{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenBytes+1))
	if err != nil {
		return Token{}, httpx.SafeError(ctx, errToken)
	}
	if len(body) > maxTokenBytes {
		return Token{}, errToken
	}
	return decodeToken(body)
}

func decodeToken(body []byte) (Token, error) {
	var wire struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Type    string `json:"token_type"`
		Expires int64  `json:"expires_in"`
	}
	if json.Unmarshal(body, &wire) != nil || !validBearer(wire.Access) || wire.Refresh == "" || !strings.EqualFold(wire.Type, "Bearer") || wire.Expires <= 0 || wire.Expires > int64((1<<63-1)/time.Second) {
		return Token{}, errToken
	}
	return Token{Access: wire.Access, Refresh: wire.Refresh, Expires: time.Now().Add(time.Duration(wire.Expires) * time.Second)}, nil
}

// Revoke explicitly revokes a token through the fixed revocation endpoint.
// An already-revoked or unknown token is a successful revocation on Tentura.
func (c *Client) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return errInput
	}
	resp, err := c.postForm(ctx, "/oauth/revoke", url.Values{"token": {token}})
	if err != nil {
		return err
	}
	if err := resp.Body.Close(); err != nil {
		return httpx.SafeError(ctx, errOAuth)
	}
	return nil
}

func (c *Client) postForm(ctx context.Context, path string, form url.Values) (*http.Response, error) {
	form.Set("client_id", c.clientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, httpx.SafeError(ctx, errOAuth)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, httpx.SafeError(ctx, errOAuth)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || invalidGrant(resp) {
			return nil, ErrUnauthorized
		}
		return nil, errOAuth
	}
	return resp, nil
}

// Call initializes the pinned SDK streamable HTTP client on MCP 2025-11-25 and
// invokes one tool once. It returns the tool's structured JSON, or its JSON text
// payload for legacy error results. In particular confirmation_required and
// other tool-level refusals are returned as JSON with a nil Go error; the caller
// must interpret their code. No confirmation is accepted automatically.
// HTTP, JSON-RPC, and malformed/non-JSON result failures return sanitized errors.
func (c *Client) Call(ctx context.Context, accessToken, tool string, args map[string]any) (json.RawMessage, error) {
	if !validBearer(accessToken) || strings.TrimSpace(tool) == "" {
		return nil, errInput
	}
	limit := int64(1 << 20)
	if tool == "tentura_request_cover" {
		// A 10 MiB photo appears in both structuredContent and the JSON text fallback.
		limit = 28 << 20
	}
	trans, err := transport.NewStreamableHTTP(c.origin+"/mcp",
		transport.WithHTTPBasicClient(c.http),
		transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + accessToken, "MCP-Protocol-Version": legacyVersion}),
		transport.WithHTTPMaxMessageBytes(limit),
		transport.WithHTTPLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		return nil, errMCP
	}
	sdk := mcpclient.NewClient(trans, mcpclient.WithProtocolVersion(legacyVersion), mcpclient.WithManualInputRoundTrips())
	defer sdk.Close()
	if err := initializeSDK(ctx, sdk); err != nil {
		return nil, err
	}
	result, err := sdk.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: args}})
	if err != nil {
		return nil, mcpError(ctx, err)
	}
	return toolResult(result)
}

func initializeSDK(ctx context.Context, sdk *mcpclient.Client) error {
	if err := sdk.Start(ctx); err != nil {
		return mcpError(ctx, err)
	}
	initialized, err := sdk.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: legacyVersion,
		ClientInfo:      mcp.Implementation{Name: "tentura-assistant", Version: "1.0.0"},
	}})
	if err != nil {
		return mcpError(ctx, err)
	}
	if initialized.ProtocolVersion != legacyVersion {
		return errMCP
	}
	return nil
}

func toolResult(result *mcp.CallToolResult) (json.RawMessage, error) {
	if result == nil {
		return nil, errResult
	}
	if len(result.RawStructuredContent) > 0 && string(result.RawStructuredContent) != "null" {
		return append(json.RawMessage(nil), result.RawStructuredContent...), nil
	}
	if result.StructuredContent != nil {
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return nil, errResult
		}
		return body, nil
	}
	return legacyToolResult(result.Content)
}

func legacyToolResult(content []mcp.Content) (json.RawMessage, error) {
	if len(content) == 1 {
		if text, ok := mcp.AsTextContent(content[0]); ok && json.Valid([]byte(text.Text)) {
			return json.RawMessage(text.Text), nil
		}
	}
	return nil, errResult
}

func validBearer(s string) bool {
	if s == "" {
		return false
	}
	// RFC 6750 b64token, including optional trailing padding.
	unpadded := strings.TrimRight(s, "=")
	if unpadded == "" {
		return false
	}
	return validCredentialChars(unpadded, "-._~+/")
}

func validCredentialChars(s, punctuation string) bool {
	for _, b := range []byte(s) {
		if !asciiAlphanumeric(b) && !strings.ContainsRune(punctuation, rune(b)) {
			return false
		}
	}
	return true
}

func asciiAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func mcpError(ctx context.Context, err error) error {
	if errors.Is(err, transport.ErrAuthorizationRequired) {
		return ErrUnauthorized
	}
	return httpx.SafeError(ctx, errMCP)
}

func invalidGrant(resp *http.Response) bool {
	if resp.StatusCode != http.StatusBadRequest {
		return false
	}
	var body struct {
		Error string `json:"error"`
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxTokenBytes)).Decode(&body) == nil && body.Error == "invalid_grant"
}

// NewDevTester accepts an opaque ID from dev's dynamic client registration.
// This native client is never configurable for another deployment.
func NewDevTester(id string) *Client {
	c, _ := New("https://dev.tentura.io", "https://dev.tentura.io", "http://127.0.0.1:38764/oauth/callback")
	c.clientID = id
	return c
}
