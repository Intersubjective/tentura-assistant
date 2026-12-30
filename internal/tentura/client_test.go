package tentura

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testID = "https://assistant.example/oauth/client.json"
const testRedirect = "https://assistant.example/oauth/callback"
const testVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"

func localClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	c, err := New(server.URL, testID, testRedirect)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = server.Client().Transport
	return c, server
}

func TestNewValidation(t *testing.T) {
	for _, origin := range []string{"http://example.com", "https://u:p@example.com", "https://example.com/api", "https://example.com?x=1", "https://example.com#fragment", "https://example.com?", "https://example.com/#", "//example.com", "https:///", "https://example.com:bad", "https://example.com:0", "https://example.com:65536"} {
		t.Run(origin, func(t *testing.T) {
			if _, err := New(origin, testID, testRedirect); err == nil {
				t.Fatal("accepted invalid origin")
			}
		})
	}
	for _, id := range []string{"", "public-id", "http://assistant.example/client.json", "https://u:p@assistant.example/client.json", "https://assistant.example/client.json#x"} {
		if _, err := New("https://tentura.example", id, testRedirect); err == nil {
			t.Errorf("accepted client ID %q", id)
		}
	}
	for _, redirect := range []string{"", "relative", "http://attacker.example/callback", "https://user@assistant.example/callback", "https://assistant.example/callback#x"} {
		if _, err := New("https://tentura.example", testID, redirect); err == nil {
			t.Errorf("accepted redirect %q", redirect)
		}
	}
	if _, err := New("https://tentura.example/", testID, "http://127.0.0.1:1234/callback"); err != nil {
		t.Fatalf("loopback redirect: %v", err)
	}
}

func TestAuthorize(t *testing.T) {
	c, err := New("https://tentura.example/", testID, testRedirect)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(c.Authorize("opaque state + &", testVerifier))
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "tentura.example" || u.Path != "/oauth/authorize" {
		t.Fatalf("wrong endpoint: %s", u)
	}
	want := url.Values{"response_type": {"code"}, "client_id": {testID}, "redirect_uri": {testRedirect}, "state": {"opaque state + &"}, "code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, "code_challenge_method": {"S256"}, "resource": {"https://tentura.example/mcp"}, "scope": {"tentura.read requests.write"}}
	if !reflect.DeepEqual(u.Query(), want) {
		t.Fatalf("query = %v, want %v", u.Query(), want)
	}
	for _, pair := range [][2]string{{"", testVerifier}, {"state", "short"}, {"state", strings.Repeat("a", 129)}, {"state", strings.Repeat("!", 43)}} {
		if got := c.Authorize(pair[0], pair[1]); got != "" {
			t.Fatal("accepted invalid authorization input")
		}
	}
}

func TestOAuthExchangeRefreshRevoke(t *testing.T) {
	var origin string
	var calls int
	c, server := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Error("expected form POST")
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("public client sent authorization")
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		want := url.Values{"client_id": {testID}}
		switch calls {
		case 1:
			if r.URL.Path != "/oauth/token" {
				t.Error("wrong token path")
			}
			want.Set("grant_type", "authorization_code")
			want.Set("code", "code + &")
			want.Set("code_verifier", testVerifier)
			want.Set("redirect_uri", testRedirect)
			want.Set("resource", origin+"/mcp")
		case 2:
			want.Set("grant_type", "refresh_token")
			want.Set("refresh_token", "refresh-1")
			want.Set("resource", origin+"/mcp")
		case 3:
			if r.URL.Path != "/oauth/revoke" {
				t.Error("wrong revoke path")
			}
			want.Set("token", "refresh-2")
		default:
			t.Error("unexpected retry")
		}
		if !reflect.DeepEqual(r.PostForm, want) {
			t.Errorf("form = %v, want %v", r.PostForm, want)
		}
		if calls < 3 {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, calls, calls)
		}
	})
	origin = server.URL
	before := time.Now()
	token, err := c.Exchange(context.Background(), "code + &", testVerifier)
	if err != nil {
		t.Fatal(err)
	}
	if token.Access != "access-1" || token.Refresh != "refresh-1" || token.Expires.Before(before.Add(3599*time.Second)) || token.Expires.After(time.Now().Add(3601*time.Second)) {
		t.Fatalf("unexpected token: %#v", token)
	}
	token, err = c.Refresh(context.Background(), token.Refresh)
	if err != nil || token.Access != "access-2" || token.Refresh != "refresh-2" {
		t.Fatalf("refresh failed: %v", err)
	}
	if err := c.Revoke(context.Background(), token.Refresh); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestOAuthFailureSafety(t *testing.T) {
	for _, status := range []int{400, 401, 403, 429, 500, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var hits atomic.Int32
			c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Location", "/stolen")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":"SECRET server details"}`)
			})
			_, err := c.Exchange(context.Background(), "SECRET code", testVerifier)
			if err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe error: %v", err)
			}
			if errors.Is(err, ErrUnauthorized) != (status == 401) {
				t.Fatalf("unauthorized mismatch: %v", err)
			}
			_, err = c.Refresh(context.Background(), "SECRET refresh")
			if err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe refresh error: %v", err)
			}
			err = c.Revoke(context.Background(), "SECRET refresh")
			if err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe revoke error: %v", err)
			}
			if hits.Load() != 3 {
				t.Fatal("followed redirect or retried")
			}
		})
	}
	for _, body := range []string{`invalid SECRET`, `{}`, `{"access_token":"a","token_type":"MAC","expires_in":3600}`, `{"access_token":"a","token_type":"Bearer","expires_in":0}`, `{"access_token":"a","token_type":"Bearer","expires_in":1} {}`, strings.Repeat("x", 70000)} {
		t.Run("malformed", func(t *testing.T) {
			c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
			if _, err := c.Exchange(context.Background(), "code", testVerifier); err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe token response: %v", err)
			}
		})
	}
}

func TestInvalidInputsDoNotSend(t *testing.T) {
	c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent invalid input") })
	if _, err := c.Exchange(context.Background(), "", testVerifier); err == nil {
		t.Error("accepted empty code")
	}
	if _, err := c.Exchange(context.Background(), "code", "bad"); err == nil {
		t.Error("accepted invalid verifier")
	}
	if _, err := c.Refresh(context.Background(), ""); err == nil {
		t.Error("accepted empty refresh")
	}
	if err := c.Revoke(context.Background(), ""); err == nil {
		t.Error("accepted empty revocation")
	}
	if _, err := c.Call(context.Background(), "", "tool", nil); err == nil {
		t.Error("accepted empty access token")
	}
	if _, err := c.Call(context.Background(), "token", "", nil); err == nil {
		t.Error("accepted empty tool")
	}
	if _, err := c.Call(context.Background(), "token\r\nSECRET", "tool", nil); err == nil {
		t.Error("accepted invalid bearer")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Exchange(ctx, "code", testVerifier); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation = %v", err)
	}
}

func TestCallContract(t *testing.T) {
	for _, tc := range []struct{ name, result, want string }{
		{"structured draft", `{"structuredContent":{"request_id":"draft-1","sequence":9007199254740993},"content":[{"type":"text","text":"ignored"}]}`, `{"request_id":"draft-1","sequence":9007199254740993}`},
		{"confirmation", `{"isError":true,"content":[{"type":"text","text":"{\"code\":\"confirmation_required\",\"operation_id\":\"confirm-1\",\"summary\":\"Confirm the action.\",\"next_step\":\"Repeat with confirm: true.\"}"}]}`, `{"code":"confirmation_required","operation_id":"confirm-1","summary":"Confirm the action.","next_step":"Repeat with confirm: true."}`},
		{"tool refusal", `{"isError":true,"content":[{"type":"text","text":"{\"code\":\"rate_limited\",\"retry_after_seconds\":5}"}]}`, `{"code":"rate_limited","retry_after_seconds":5}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer access" {
					t.Error("incorrect MCP transport request")
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						Protocol string         `json:"protocolVersion"`
						Name     string         `json:"name"`
						Args     map[string]any `json:"arguments"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				methods = append(methods, req.Method)
				w.Header().Set("Content-Type", "application/json")
				switch req.Method {
				case "initialize":
					if req.Params.Protocol != "2025-11-25" {
						t.Error("not pinned to legacy version")
					}
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"Tentura","version":"1"}}}`, req.ID)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/call":
					if r.Header.Get("MCP-Protocol-Version") != "2025-11-25" || req.Params.Name != "tentura_request_draft" || req.Params.Args["title"] != "A draft" || req.Params.Args["operation_id"] != "op-1" {
						t.Error("incorrect call parameters")
					}
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, tc.result)
				default:
					t.Errorf("unexpected method %s", req.Method)
				}
			})
			got, err := c.Call(context.Background(), "access", "tentura_request_draft", map[string]any{"title": "A draft", "operation_id": "op-1"})
			if err != nil {
				t.Fatal(err)
			}
			// Compare compact JSON without decoding numbers through float64.
			var gotValue, wantValue any
			d := json.NewDecoder(strings.NewReader(string(got)))
			d.UseNumber()
			if err := d.Decode(&gotValue); err != nil {
				t.Fatal(err)
			}
			d = json.NewDecoder(strings.NewReader(tc.want))
			d.UseNumber()
			if err := d.Decode(&wantValue); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotValue, wantValue) {
				t.Fatalf("result = %s, want %s", got, tc.want)
			}
			if !reflect.DeepEqual(methods, []string{"initialize", "notifications/initialized", "tools/call"}) {
				t.Fatalf("MCP methods = %v", methods)
			}
		})
	}
}

func TestCallFailureSafety(t *testing.T) {
	for _, stage := range []string{"initialize", "notifications/initialized", "tools/call"} {
		for _, status := range []int{401, 403, 500, 307, 200} {
			t.Run(fmt.Sprintf("%s/%d", stage, status), func(t *testing.T) {
				var failed atomic.Int32
				c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					w.Header().Set("Content-Type", "application/json")
					if req.Method == stage {
						failed.Add(1)
						w.Header().Set("Location", "/leak")
						w.WriteHeader(status)
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"SECRET server error"}}`, req.ID)
						return
					}
					if req.Method == "notifications/initialized" {
						w.WriteHeader(202)
						return
					}
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"Tentura","version":"1"}}}`, req.ID)
				})
				_, err := c.Call(context.Background(), "SECRET-token", "tool", nil)
				if err == nil || strings.Contains(err.Error(), "SECRET") {
					t.Fatalf("unsafe error: %v", err)
				}
				if errors.Is(err, ErrUnauthorized) != (status == 401) {
					t.Fatalf("unauthorized mismatch: %v", err)
				}
				if failed.Load() != 1 {
					t.Fatal("retried call or followed redirect")
				}
			})
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingCloseBody struct{ original io.ReadCloser }

func (b failingCloseBody) Read(p []byte) (int, error) { return b.original.Read(p) }
func (b failingCloseBody) Close() error {
	_ = b.original.Close()
	return errors.New("SECRET transport details")
}

func TestRevokeCloseErrorIsSanitized(t *testing.T) {
	c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	base := c.http.Transport
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		if err == nil {
			resp.Body = failingCloseBody{resp.Body}
		}
		return resp, err
	})
	err := c.Revoke(context.Background(), "refresh-token")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("unsafe revocation close error: %v", err)
	}
}

func TestCallInvalidResultsAreSanitized(t *testing.T) {
	for _, result := range []string{
		`{}`, `{"content":[]}`, `{"content":[{"type":"text","text":"SECRET plain failure"}]}`,
		`{"content":[{"type":"text","text":"{} trailing SECRET"}]}`,
		`{"content":[{"type":"text","text":"{}"},{"type":"text","text":"{}"}]}`,
		`{"resultType":"input_required","requestState":"pending","inputRequests":{}}`,
	} {
		t.Run(result, func(t *testing.T) {
			var calls atomic.Int32
			c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch req.Method {
				case "initialize":
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"Tentura","version":"1"}}}`, req.ID)
				case "notifications/initialized":
					w.WriteHeader(202)
				case "tools/call":
					calls.Add(1)
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
				default:
					t.Error("unexpected MCP request")
				}
			})
			_, err := c.Call(context.Background(), "access", "tool", nil)
			if err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe malformed result error: %v", err)
			}
			if calls.Load() != 1 {
				t.Fatal("automatically repeated a tool call")
			}
		})
	}
}

func TestCallStreamableSSE(t *testing.T) {
	c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"Tentura","version":"1"}}`
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			result = `{"content":[{"type":"text","text":"{\"request_id\":\"draft-1\"}"}]}`
		default:
			t.Error("unexpected MCP request")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n", req.ID, result)
	})
	got, err := c.Call(context.Background(), "access", "tool", nil)
	if err != nil || string(got) != `{"request_id":"draft-1"}` {
		t.Fatalf("SSE result = %s, error = %v", got, err)
	}
}

func TestCancellationDoesNotSend(t *testing.T) {
	c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent cancelled request") })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Refresh(ctx, "refresh"); !errors.Is(err, context.Canceled) {
		t.Errorf("Refresh cancellation: %v", err)
	}
	if err := c.Revoke(ctx, "refresh"); !errors.Is(err, context.Canceled) {
		t.Errorf("Revoke cancellation: %v", err)
	}
	if _, err := c.Call(ctx, "access", "tool", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Call cancellation: %v", err)
	}
}

func TestRevokedRefreshIsDistinguishable(t *testing.T) {
	c, _ := localClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"invalid_grant","error_description":"SECRET"}`)
	})
	_, err := c.Refresh(t.Context(), "revoked")
	if !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), "SECRET") {
		t.Fatal(err)
	}
}

func TestOnlyCoverAcceptsLargeImageResponses(t *testing.T) {
	payload := strings.Repeat("A", 2<<20)
	c, _ := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"Tentura","version":"1"}}}`, req.ID)
		case "tools/call":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"structuredContent":{"base64":"%s"},"content":[]}}`, req.ID, payload)
		default:
			w.WriteHeader(202)
		}
	})
	if _, err := c.Call(t.Context(), "access", "tentura_request_get", nil); err == nil {
		t.Fatal("ordinary tool accepted oversized data")
	}
	if b, err := c.Call(t.Context(), "access", "tentura_request_cover", nil); err != nil || len(b) < len(payload) {
		t.Fatal("cover", err)
	}
}
