package tentura

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/Intersubjective/tentura-assistant/internal/catalog"
)

// Tentura accepts stateless JSON-RPC. Decode the raw schema: the SDK's Tool
// projection loses kind, scopes and some JSON Schema constraints (e.g. oneOf).
func (c *Client) List(ctx context.Context, token string) (catalog.List, error) {
	if !validBearer(token) {
		return nil, errInput
	}
	var tools []*catalog.Tool
	params := map[string]string{}
	for page := 1; page <= 16; page++ {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": page, "method": "tools/list", "params": params})
		req, err := http.NewRequestWithContext(ctx, "POST", c.origin+"/mcp", bytes.NewReader(body))
		if err != nil {
			return nil, errInput
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("MCP-Protocol-Version", legacyVersion)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, errMCP
		}
		const limit = 2 << 20
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return nil, ErrUnauthorized
		}
		var rpc struct {
			Result struct {
				Tools      []*catalog.Tool
				NextCursor string
			}
		}
		if err != nil || len(b) > limit || resp.StatusCode != 200 || json.Unmarshal(b, &rpc) != nil || rpc.Result.Tools == nil {
			return nil, errMCP
		}
		tools = append(tools, rpc.Result.Tools...)
		if rpc.Result.NextCursor == "" {
			return catalog.New(tools)
		}
		params["cursor"] = rpc.Result.NextCursor
	}
	return nil, errMCP
}
