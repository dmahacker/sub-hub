package airuntime

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"mime"
	"net/http"
)

const latestProtocol = "2025-11-25"

func supportedVersion(v string) bool {
	return v == latestProtocol || v == "2025-06-18" || v == "2025-03-26"
}

type rpcRequest struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id"`
	Method  string         `json:"method"`
	Params  jsontext.Value `json:"params"`
	Result  jsontext.Value `json:"result"`
	Error   jsontext.Value `json:"error"`
}

func (req rpcRequest) valid() bool {
	if req.Version != "2.0" || (req.ID != nil && req.ID.Kind() != '"' && req.ID.Kind() != '0') {
		return false
	}
	if req.Method != "" {
		return req.Result == nil && req.Error == nil
	}
	// A JSON-RPC response has an ID, no params, and either result or error.
	return req.ID != nil && req.Params == nil && (req.Result != nil) != (req.Error != nil)
}

func rpcReply(w http.ResponseWriter, status int, id jsontext.Value, result any) {
	key := "result"
	if _, ok := result.(rpcError); ok {
		key = "error"
	}
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, key: result})
	if err != nil || len(data) > maxResponse {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCP serves the stateless Streamable HTTP JSON subset. The caller must enforce
// TLS, Origin and token authentication and supply only the permitted tools.
func MCP(w http.ResponseWriter, r *http.Request, tools []Tool, call Call) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed) // no SSE or session deletion
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersion(v) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	const maxBody = 128 << 10
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if len(data) > maxBody {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || !jsontext.Value(data).IsValid() {
		rpcReply(w, 400, nil, rpcError{-32700, "Parse error"})
		return
	}
	var req rpcRequest
	if json.Unmarshal(data, &req) != nil || !req.valid() {
		rpcReply(w, 400, nil, rpcError{-32600, "Invalid Request"})
		return
	}
	if req.ID == nil || req.Method == "" {
		// Acknowledge notifications and responses without dispatching tools.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	rpcReply(w, 200, req.ID, req.dispatch(r, tools, call))
}

func (req rpcRequest) dispatch(r *http.Request, tools []Tool, call Call) any {
	invalid := rpcError{-32602, "Invalid params"}
	if req.Params != nil && req.Params.Kind() != '{' {
		return invalid
	}
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) != nil || params.ProtocolVersion == "" {
			return invalid
		}
		if !supportedVersion(params.ProtocolVersion) {
			params.ProtocolVersion = latestProtocol
		}
		return map[string]any{
			"protocolVersion": params.ProtocolVersion,
			"capabilities":    map[string]any{"tools": struct{}{}},
			"serverInfo":      map[string]string{"name": "sub-hub", "version": "1"},
		}
	case "ping":
		return struct{}{}
	case "tools/list":
		return map[string]any{"tools": tools}
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments jsontext.Value `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &params) != nil {
			return invalid
		}
		if params.Arguments == nil {
			params.Arguments = jsontext.Value(`{}`)
		}
		if !validCallArgs(tools, params.Name, params.Arguments) {
			return invalid
		}
		text, err := invoke(r.Context(), call, params.Name, []byte(params.Arguments))
		if err != nil {
			text = err.Error() // invoke returns only fixed, safe errors
		}
		return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": err != nil}
	default:
		return rpcError{-32601, "Method not found"}
	}
}
