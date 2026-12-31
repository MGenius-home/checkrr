package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/store"
	"github.com/gin-gonic/gin"
)

const mcpProtocolVersion = "2025-03-26"

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id,omitempty"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonRPCError `json:"error,omitempty"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (w *Webserver) handleMCP(c *gin.Context) {
	var req jsonRPCRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}

	// JSON-RPC notification (no id) expects 202 Accepted with empty body.
	if strings.HasPrefix(req.Method, "notifications/") {
		c.Status(http.StatusAccepted)
		return
	}

	allowWrite := w.mcpAllowWrite && isFullAccess(c)

	switch req.Method {
	case "initialize":
		c.JSON(http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "checkrr",
					"version": w.version,
				},
			},
		})
	case "ping":
		c.JSON(http.StatusOK, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		c.JSON(http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": w.mcpTools(allowWrite),
			},
		})
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			c.JSON(http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "invalid params: " + err.Error()},
			})
			return
		}
		result, rpcErr := w.callMCPTool(c.Request.Context(), params.Name, params.Arguments, allowWrite)
		if rpcErr != nil {
			c.JSON(http.StatusOK, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
			return
		}
		raw, _ := json.MarshalIndent(result, "", "  ")
		c.JSON(http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": string(raw)},
				},
			},
		})
	default:
		c.JSON(http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method},
		})
	}
}

func (w *Webserver) mcpTools(allowWrite bool) []mcpToolDef {
	tools := []mcpToolDef{
		{
			Name:        "get_summary",
			Description: "Return a compact status headline, scan progress, open finding counts, recent findings, and attention items.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"includeFindings": map[string]any{"type": "integer", "description": "Number of open findings to include (0-50, default 5)."},
				},
			},
		},
		{
			Name:        "get_status",
			Description: "Return the full live scan state snapshot including inventory, per-root progress, active jobs, and recent outcomes.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "list_findings",
			Description: "List findings (corrupt, suspect, policy, unrecognized, permission) with optional filters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status":   map[string]any{"type": "string", "description": "open|acknowledged|ignored|resolved|all"},
					"category": map[string]any{"type": "string", "description": "corrupt|suspect|policy|unrecognized|permission"},
					"root":     map[string]any{"type": "string"},
					"query":    map[string]any{"type": "string"},
					"limit":    map[string]any{"type": "integer"},
					"offset":   map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "get_finding",
			Description: "Fetch full details and untruncated ffmpeg/ffprobe error output for a single finding ID.",
			InputSchema: map[string]any{
				"type":       "object",
				"required":   []string{"id"},
				"properties": map[string]any{"id": map[string]any{"type": "string"}},
			},
		},
		{
			Name:        "list_runs",
			Description: "List historical scan runs ordered newest first.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "get_events_since",
			Description: "Poll durable notable events since a cursor sequence number.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since": map[string]any{"type": "integer"},
					"limit": map[string]any{"type": "integer"},
					"types": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Name:        "get_library_stats",
			Description: "Return library health inventory grouped by root, media type, video/audio codec, and resolution.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_system_info",
			Description: "Return checkrr version, read-only mode flag, schedule, config summary, and connection statuses.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}

	if allowWrite {
		tools = append(tools,
			mcpToolDef{
				Name:        "start_scan",
				Description: "Start a read-only media scan, optionally scoped to specific paths within configured checkpath roots.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
				},
			},
			mcpToolDef{
				Name:        "cancel_scan",
				Description: "Request cancellation of the currently running scan.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			},
			mcpToolDef{
				Name:        "recheck_finding",
				Description: "Re-run integrity checking on a single finding's file (read-only). If missing, resolves as removed even during an active scan.",
				InputSchema: map[string]any{
					"type":       "object",
					"required":   []string{"id"},
					"properties": map[string]any{"id": map[string]any{"type": "string"}},
				},
			},
			mcpToolDef{
				Name:        "prune_missing_findings",
				Description: "Check all open/acknowledged findings against disk and resolve any whose file no longer exists as removed (safe during an active scan).",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			},
			mcpToolDef{
				Name:        "update_finding_status",
				Description: "Update a finding's status to open, acknowledged, ignored, or resolved (does not modify files on disk).",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"id", "status"},
					"properties": map[string]any{
						"id":     map[string]any{"type": "string"},
						"status": map[string]any{"type": "string", "enum": []string{"open", "acknowledged", "ignored", "resolved"}},
					},
				},
			},
		)
	}
	return tools
}

func (w *Webserver) callMCPTool(ctx context.Context, name string, args map[string]any, allowWrite bool) (any, *jsonRPCError) {
	strArg := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	intArg := func(k string, def int) int {
		if v, ok := args[k].(float64); ok {
			return int(v)
		}
		return def
	}

	switch name {
	case "get_summary":
		res, err := w.buildSummary(ctx, intArg("includeFindings", 5))
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return res, nil
	case "get_status":
		res, err := w.buildStatus()
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return res, nil
	case "list_findings":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		page, err := w.store.ListFindings(store.FindingFilter{
			Status:   strArg("status"),
			Category: strArg("category"),
			Root:     strArg("root"),
			Query:    strArg("query"),
			Limit:    intArg("limit", 50),
			Offset:   intArg("offset", 0),
		})
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return page, nil
	case "get_finding":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		f, err := w.store.GetFinding(strArg("id"))
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return f, nil
	case "list_runs":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		runs, err := w.store.ListRuns(intArg("limit", 20), "")
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"items": runs}, nil
	case "get_events_since":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		var types []string
		if raw, ok := args["types"].([]any); ok {
			for _, v := range raw {
				if s, ok := v.(string); ok && s != "" {
					types = append(types, s)
				}
			}
		}
		since := int64(intArg("since", 0))
		items, nextCursor, hasMore, oldestSeq, latestSeq, err := w.store.ListEventsSince(since, intArg("limit", 200), types)
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{
			"events":        items,
			"nextCursor":    nextCursor,
			"hasMore":       hasMore,
			"oldestCursor":  oldestSeq,
			"currentCursor": latestSeq,
		}, nil
	case "get_library_stats":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		stats, err := w.store.GetLibraryStats()
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return stats, nil
	case "get_system_info":
		return w.buildSystemInfo(ctx), nil

	case "start_scan", "cancel_scan", "recheck_finding", "prune_missing_findings", "update_finding_status":
		if !allowWrite {
			return nil, &jsonRPCError{Code: -32001, Message: "write tools are disabled for this MCP server or API key"}
		}
		return w.callMCPWriteTool(ctx, name, args)

	default:
		return nil, &jsonRPCError{Code: -32601, Message: fmt.Sprintf("unknown tool: %s", name)}
	}
}

func (w *Webserver) callMCPWriteTool(ctx context.Context, name string, args map[string]any) (any, *jsonRPCError) {
	strArg := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	switch name {
	case "start_scan":
		if w.checkrr == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "engine unavailable"}
		}
		var paths []string
		if raw, ok := args["paths"].([]any); ok {
			for _, v := range raw {
				if s, ok := v.(string); ok && s != "" {
					paths = append(paths, s)
				}
			}
		}
		runID, err := w.checkrr.StartAsync(context.Background(), check.ScanOptions{Trigger: "mcp", Paths: paths})
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"runId": runID, "status": "starting", "paths": paths}, nil
	case "cancel_scan":
		if w.checkrr == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "engine unavailable"}
		}
		if err := w.checkrr.Cancel(); err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"status": "cancelling"}, nil
	case "recheck_finding":
		if w.store == nil || w.checkrr == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "engine unavailable"}
		}
		f, err := w.store.GetFinding(strArg("id"))
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		res, err := w.checkrr.RecheckFile(ctx, f.Path)
		if err != nil {
			if errors.Is(err, check.ErrScanRunning) {
				return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
			}
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return res, nil
	case "prune_missing_findings":
		if w.store == nil || w.checkrr == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "engine unavailable"}
		}
		items, err := w.checkrr.PruneMissingFindings(ctx)
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"resolvedCount": len(items), "items": items}, nil
	case "update_finding_status":
		if w.store == nil {
			return nil, &jsonRPCError{Code: -32000, Message: "store unavailable"}
		}
		updated, err := w.store.UpdateFindingStatus(strArg("id"), strArg("status"))
		if err != nil {
			return nil, &jsonRPCError{Code: -32000, Message: err.Error()}
		}
		return updated, nil
	default:
		return nil, &jsonRPCError{Code: -32601, Message: "unknown write tool"}
	}
}
