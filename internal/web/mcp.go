package web

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"finplan/internal/storage"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var mcpPolicy = map[string]storage.GrantSet{
	"list_plans":        storage.PlansRead,
	"get_plan":          storage.PlansRead,
	"compare_scenarios": analysisGrants,
	"run_projection":    analysisGrants,
	"estimate_benefit":  storage.ProjectionsRun,
}

func mcpScopes(name string) []string { return grantedNames(mcpPolicy[name]) }
func canCallMCP(have storage.GrantSet, name string) bool {
	need := mcpPolicy[name]
	return have.Valid() && need.Valid() && have&need == need
}

type mcpOwnerKey struct{}

func withMCPOwner(ctx context.Context, owner *storage.Store) context.Context {
	return context.WithValue(ctx, mcpOwnerKey{}, owner)
}
func mcpOwner(ctx context.Context) *storage.Store { return ctx.Value(mcpOwnerKey{}).(*storage.Store) }

type mcpRequestKey struct{}

// Each stateless POST carries exactly one message. The SDK closes the temporary
// session before returning to the HTTP handler, which releases admission after writing.
type mcpRequest struct {
	ctx           context.Context
	grant         storage.MCPGrant
	tool, outcome string
	slot, busy    bool
}

func newMCPTransport() http.Handler {
	logger := slog.New(slog.DiscardHandler)
	s := mcp.NewServer(&mcp.Implementation{Name: "finplan", Version: "1"}, &mcp.ServerOptions{
		Logger: logger, Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25"},
	})
	registerMCPTools(s)
	s.AddReceivingMiddleware(mcpAuthorize)
	// The listener may be loopback behind the configured TLS terminator.
	// serveMCP enforces the exact public Host and Origin before dispatch.
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, Logger: logger, MaxRequestBodyBytes: 1 << 20,
		DisableLocalhostProtection: true, PropagateRequestCancellation: true,
	})
}

func mcpAuthorize(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "initialize", "notifications/initialized", "ping", "server/discover", "tools/list":
			return next(ctx, method, req)
		case "tools/call":
		default:
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Unsupported method"}
		}
		state := ctx.Value(mcpRequestKey{}).(*mcpRequest)
		params := req.GetParams().(*mcp.CallToolParamsRaw)
		state.outcome = "denied"
		if _, ok := mcpPolicy[params.Name]; !ok || !req.GetID().IsValid() {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Unknown tool or missing request ID"}
		}
		state.tool = params.Name
		if !canCallMCP(state.grant.Grants, state.tool) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "Insufficient scope"}
		}
		state.outcome = "failed"
		if len(params.Arguments) > 4096 {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Tool input too large"}
		}
		// Match REST's int64 syntax before the SDK normalizes 1.0 and 1e2
		// to integers. The SDK still enforces the closed comparison schema.
		if state.tool == "compare_scenarios" && json.Unmarshal(params.Arguments, new(compareInput)) != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Invalid comparison arguments"}
		}
		if state.tool == "run_projection" || state.tool == "compare_scenarios" {
			select {
			case projectionSlots <- struct{}{}:
				state.slot = true
			default:
				state.busy = true
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Projections busy"}
			}
		}
		// The legacy SDK session can outlive the HTTP request. Use the original
		// context for storage and calculations on both protocol revisions.
		result, err := next(state.ctx, method, req) //nolint:contextcheck // state.ctx carries the original HTTP request cancellation.
		if err == nil {
			out := result.(*mcp.CallToolResult)
			if !out.IsError {
				state.outcome = "success"
			} else if out.GetError() == nil || !mcpSafeToolError(out.GetError().Error()) {
				*out = mcp.CallToolResult{}
				out.SetError(errors.New("invalid tool arguments, check the input schema"))
			}
		}
		return result, err
	}
}

func (m *mcpService) challenge(w http.ResponseWriter, status int, reason string, scopes []string) {
	challenge := `Bearer resource_metadata="` + m.issuer + resourceInfoPath + `", scope="` + strings.Join(scopes, " ") + `"`
	if reason != "" {
		challenge += `, error="` + reason + `"`
	}
	w.Header().Set("WWW-Authenticate", challenge)
	http.Error(w, "MCP authorization required", status)
}

func (h *hosted) handleMCP(w http.ResponseWriter, r *http.Request) {
	m := h.mcp
	auth := r.Header.Values("Authorization")
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(auth) != 1 || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > 256 || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("X-Finplan-View")) != 0 {
		m.challenge(w, 401, "", grantedNames(analysisGrants))
		return
	}
	owner, grant, err := h.store.AuthenticateMCP(r.Context(), token, m.resource)
	if err != nil && !errors.Is(err, storage.ErrAccessRevoked) {
		http.Error(w, "MCP authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	_, known := m.clients[grant.Client]
	if err != nil || !known {
		m.challenge(w, 401, "invalid_token", grantedNames(analysisGrants))
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "cannot read request within 1 MiB", 413)
		return
	}
	// JSON v2 rejects duplicate members (including escaped spellings) before
	// the SDK can merge overrides. Leave MCP header validation to the SDK.
	var message struct {
		ID jsontext.Value `json:"id"`
	}
	if len(r.Header.Values("Content-Type")) != 1 || jsontext.Value(raw).Kind() != '{' || json.Unmarshal(raw, &message) != nil {
		http.Error(w, "expected a single JSON-RPC object", 400)
		return
	}
	if !validMCPID(message.ID) {
		http.Error(w, "MCP request ID must be a string or signed 64-bit integer", 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.Header.Del("Authorization")
	requestCtx := withMCPOwner(r.Context(), owner)
	state := &mcpRequest{ctx: requestCtx, grant: grant}
	h.dispatchMCP(w, r.WithContext(context.WithValue(requestCtx, mcpRequestKey{}, state)), state)
	if state.outcome != "" {
		// Keep the bounded audit write alive after client disconnect.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)
		defer cancel()
		h.maintenance.failure(owner.RecordMCPUse(ctx, grant.ID, state.tool, state.outcome))
		h.sweepActivity(ctx)
	}
}

// The SDK accepts fractional and overflowing numeric IDs via a lossy float64
// fallback. Require exact int64 values, strings or an omitted notification ID.
func validMCPID(id jsontext.Value) bool {
	if id.Kind() == '0' {
		_, err := strconv.ParseInt(string(id), 10, 64)
		return err == nil
	}
	return id == nil || id.Kind() == '"'
}

// The SDK emits JSON for this fixed, bounded tool set. Capture errors before
// writing, since SDK diagnostics can include arbitrary request values.
type mcpResponse struct {
	http.ResponseWriter
	code     int
	body     bytes.Buffer
	overflow bool
}

func (w *mcpResponse) WriteHeader(code int) { w.code = code }
func (w *mcpResponse) Write(p []byte) (int, error) {
	// Allow the request ID plus the largest page of escaped display names.
	if len(p) > 2<<20-w.body.Len() {
		w.overflow = true
		return 0, io.ErrShortWrite
	}
	return w.body.Write(p)
}

func (h *hosted) dispatchMCP(w http.ResponseWriter, r *http.Request, state *mcpRequest) {
	defer func() {
		if state.slot {
			<-projectionSlots
		}
	}()
	reply := &mcpResponse{ResponseWriter: w, code: 200}
	h.mcp.transport.ServeHTTP(reply, r)
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Del("Content-Length")
	if reply.overflow {
		state.outcome = "failed"
		http.Error(w, "MCP response too large", 500)
		return
	}
	if state.outcome == "denied" && state.tool != "" {
		h.mcp.challenge(w, 403, "insufficient_scope", mcpScopes(state.tool))
		return
	}
	if state.busy {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Projections are busy. Retry in one second.", 503)
		return
	}
	if r.Context().Err() != nil {
		http.Error(w, "MCP request canceled or timed out", 504)
		return
	}
	data := reply.body.Bytes()
	if reply.code >= 400 && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		http.Error(w, "Invalid MCP request. Check the method, headers and protocol version.", reply.code)
		return
	}
	if reply.code >= 400 || bytes.Contains(data, []byte(`"error"`)) {
		data = safeMCPResponse(data, reply.code)
	}
	w.WriteHeader(reply.code)
	_, _ = w.Write(data)
}

// Header errors on notifications have no ID, so the SDK's response decoder
// rejects them. Only forward a recognized result or a sanitized error.
func safeMCPResponse(data []byte, status int) []byte {
	var response struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id,omitzero"`
		Error   *jsonrpc.Error `json:"error"`
		Result  jsontext.Value `json:"result,omitzero"`
	}
	if json.Unmarshal(data, &response) != nil || response.JSONRPC != "2.0" || !validMCPID(response.ID) ||
		(response.Error == nil && (status >= 400 || response.Result == nil)) {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"Invalid MCP response."}}`)
	}
	if response.Error == nil {
		return data
	}
	response.Result = nil
	detail := response.Error
	detail.Message = "Invalid MCP request. Check the method, protocol version and parameters."
	if detail.Code == mcp.CodeUnsupportedProtocolVersion {
		var versions mcp.UnsupportedProtocolVersionData
		_ = json.Unmarshal(detail.Data, &versions)
		if _, err := time.Parse(time.DateOnly, versions.Requested); err != nil {
			versions.Requested = ""
		}
		detail.Data, _ = json.Marshal(versions)
	} else {
		detail.Data = nil
	}
	safe, _ := json.Marshal(response)
	return safe
}
