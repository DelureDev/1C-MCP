// Package onec implements authenticated, schema-checked 1C operations.
package onec

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"onec-mcp/contracts"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
)

const Root = "/hs/onec_mcp/v1"
const InfoPath = Root + "/info"
const MaxResponse = 128 << 10

type Client struct {
	http                      *http.Client
	endpoint, login, password string
}

// The endpoint is supplied by the provisioned local profile or the demo, never by the MCP caller.
func New(publication, login, password string, transport http.RoundTripper) (*Client, error) {
	u, err := url.Parse(publication)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, domain.Transport
	}
	return &Client{http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, endpoint: u.JoinPath(Root).String(), login: login, password: password}, nil
}

func (c *Client) Info(ctx context.Context, id string) (domain.Info, *domain.Fault) {
	b, fault := c.exchange(ctx, id, "/info", domain.Context{}, nil)
	if fault != nil {
		return domain.Info{}, fault
	}
	return decode(b, id)
}

func (c *Client) exchange(ctx context.Context, id, path string, binding domain.Context, raw []byte, queryLimits ...domain.Limits) ([]byte, *domain.Fault) {
	return c.send(ctx, id, path, binding, raw, domain.Route{}, queryLimits...)
}

func (c *Client) send(ctx context.Context, id, path string, binding domain.Context, raw []byte, route domain.Route, queryLimits ...domain.Limits) ([]byte, *domain.Fault) {
	var zero []byte
	maxResponse := MaxResponse
	method := http.MethodGet
	timeout := 5 * time.Second
	if raw != nil {
		method = http.MethodPost
	} else if path == "/info" {
		// Opening a cold file infobase via IIS can take longer than the
		// operation budget. No query or write receives the startup grace.
		timeout = domain.InfoTimeout
	}
	if (path == domain.Validate.Path || path == domain.Execute.Path) && len(queryLimits) > 0 {
		limits := queryLimits[0]
		maxResponse = min(limits.Bytes, 2097152)
		if limits.QueryTimeoutSeconds != nil && *limits.QueryTimeoutSeconds >= 1 && *limits.QueryTimeoutSeconds <= 60 {
			timeout = time.Duration(*limits.QueryTimeoutSeconds) * time.Second
		}
	}
	if route == domain.Snapshot || route == domain.RunReport {
		limits := queryLimits[0]
		maxResponse = min(16<<20, limits.SnapshotBytes)
		// 1C may need a final wait after Cancel(), then serializes the result.
		timeout = time.Duration(limits.SnapshotTimeout+10) * time.Second
	} else if route == domain.CancelRead {
		timeout = 5 * time.Second
		maxResponse = MaxResponse
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, bytes.NewReader(raw))
	if err == nil && raw != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Expected-Instance", binding.Instance)
		req.Header.Set("X-Expected-User", binding.User)
		req.Header.Set("X-Expected-Schema", binding.Revision)
	}
	if err != nil {
		return zero, domain.Transport
	}
	req.SetBasicAuth(c.login, c.password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Call-Id", id)
	resp, err := c.http.Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		switch {
		case errors.As(err, &cert):
			return zero, domain.TLS
		case path == domain.Execute.Path:
			return zero, domain.ExecutionUnknown
		case errors.Is(err, context.DeadlineExceeded):
			return zero, domain.Timeout
		default:
			return zero, domain.Transport
		}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 400:
		return zero, domain.Invalid
	case 409:
		return zero, domain.Changed
	case 401:
		return zero, domain.Auth
	case 403:
		return zero, domain.Denied
	case 404:
		return zero, domain.Missing
	case 413:
		return zero, domain.TooLarge
	case 422:
		return zero, domain.InvalidQuery
	case 504:
		if path == domain.Execute.Path {
			return zero, domain.ExecutionUnknown
		}
		return zero, domain.Timeout
	case 429:
		return zero, domain.Busy
	default:
		return zero, domain.BadReply
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		return zero, domain.BadReply
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxResponse)+1))
	if err != nil && path == domain.Execute.Path {
		return zero, domain.ExecutionUnknown
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return zero, domain.Timeout
	}
	if err != nil {
		return zero, domain.Transport
	}
	if len(b) > maxResponse && path == domain.Execute.Path {
		return zero, domain.ExecutionUnknown
	}
	if len(b) > maxResponse {
		return zero, domain.TooLarge
	}
	return b, nil
}

func decode(b []byte, id string) (domain.Info, *domain.Fault) {
	var zero domain.Info
	var payload domain.Response
	if !wire.Valid(b) || json.Unmarshal(b, &payload) != nil || payload.CallID != id || !payload.OK {
		return zero, domain.BadReply
	}
	if payload.Data.API != "" && payload.Data.API != "1.0" {
		return zero, domain.Version
	}

	var value any
	if json.Unmarshal(b, &value) != nil || !contracts.Valid("InfoResponse", value) {
		return zero, domain.BadReply
	}
	return payload.Data, nil
}

func (c *Client) Read(ctx context.Context, id string, info domain.Info, route domain.Route, body map[string]any) (map[string]any, *domain.Fault) {
	analysis := domain.AnalysisRoute(route)
	if analysis && !domain.SupportsAnalysis(info, route == domain.RunReport || route == domain.ReportOptions) {
		return nil, domain.Denied
	}
	if (!slices.Contains(domain.Routes(), route) && route != domain.Totals && !analysis) || !slices.Contains(info.Operations, route.Operation) {
		return nil, domain.Denied
	}
	raw, err := json.Marshal(body)
	var input any
	if body == nil || err != nil || json.Unmarshal(raw, &input) != nil {
		return nil, domain.Invalid
	}
	if analysis {
		if len(raw) > domain.QueryBytes || !domain.ValidAnalysis(route, input.(map[string]any), info.Limits) {
			return nil, domain.Invalid
		}
	} else if !contracts.Valid(route.Request, input) {
		return nil, domain.Invalid
	}
	if (route == domain.Validate || route == domain.Execute) && (len(raw) > domain.QueryBytes || !domain.WithinLimits(input.(map[string]any), info.Limits)) {
		return nil, domain.Invalid
	}
	if route == domain.Totals && (!domain.TotalsSupported(info.CFE) || len(raw) > domain.QueryBytes || !domain.ValidTotals(input.(map[string]any), info.Limits)) {
		return nil, domain.Invalid
	}
	var req domain.Request
	if json.Unmarshal(raw, &req) != nil || req.Limit > info.Limits.PageSize {
		return nil, domain.Invalid
	}
	snapshot := route == domain.Snapshot || route == domain.RunReport
	badReply := domain.BadReply
	if route == domain.Execute || route == domain.Totals || snapshot {
		badReply = domain.ExecutionUnknown
	}
	b, fault := c.send(ctx, id, route.Path, info.Context(), raw, route, info.Limits)
	if fault == domain.BadReply {
		return nil, badReply
	}
	if fault != nil {
		return nil, fault
	}
	budget := info.Limits.Bytes
	if snapshot {
		budget = info.Limits.SnapshotBytes
	}
	if len(b) > budget {
		if badReply == domain.ExecutionUnknown {
			return nil, badReply
		}
		return nil, domain.TooLarge
	}
	var packet map[string]any
	if !wire.Valid(b) || json.Unmarshal(b, &packet) != nil || !contracts.Valid(route.Response, packet) || packet["call_id"] != id {
		return nil, badReply
	}
	data := packet["data"].(map[string]any)
	if route == domain.Validate {
		if data["valid"] == true {
			for _, check := range []string{"syntax", "read_policy", "sources", "fields", "parameters"} {
				if !slices.Contains(data["checked"].([]any), any(check)) {
					return nil, badReply
				}
			}
		}
		return data, nil
	}
	if route == domain.CancelRead {
		return data, nil
	}
	response := data
	if snapshot {
		switch data["state"] {
		case "unknown":
			return nil, domain.ExecutionUnknown
		case "completed":
			data = data["result"].(map[string]any)
		default:
			return response, nil
		}
	}
	if route == domain.Execute || route == domain.Totals || snapshot {
		cols, rows := data["columns"].([]any), data["rows"].([]any)
		if len(cols) > info.Limits.Columns || len(rows) != int(data["row_count"].(float64)) || len(rows) > int(input.(map[string]any)["max_rows"].(float64)) || data["scope"] != info.Scope {
			return nil, badReply
		}
		seen := map[string]bool{}
		for _, column := range cols {
			name := strings.ToUpper(column.(map[string]any)["name"].(string))
			if seen[name] {
				return nil, badReply
			}
			seen[name] = true
		}
		if route == domain.RunReport {
			fields := input.(map[string]any)["fields"].([]any)
			if len(fields) != len(cols) {
				return nil, badReply
			}
			for _, name := range fields {
				if !seen[domain.ReportColumn(name.(string))] {
					return nil, badReply
				}
			}
		}
		for _, raw := range rows {
			row := raw.([]any)
			if len(row) != len(cols) {
				return nil, badReply
			}
			for j, v := range row {
				t := cols[j].(map[string]any)["type_info"].(map[string]any)
				cell := v.(map[string]any)
				if t["types_complete"] == true && !slices.Contains(t["types"].([]any), cell["type"]) {
					return nil, badReply
				}
				if cell["type"] == "date" {
					if _, err := time.Parse("2006-01-02T15:04:05", cell["value"].(string)); err != nil {
						return nil, badReply
					}
				}
			}
		}
		if route == domain.Totals && !domain.ValidTotalsResult(input.(map[string]any), data) {
			return nil, badReply
		}
		return response, nil
	}
	key := "items"
	switch route {
	case domain.Describe:
		key = "members"
		if data["item"].(map[string]any)["object"] != req.Object {
			return nil, badReply
		}
	case domain.Search:
		for _, item := range data[key].([]any) {
			entry := item.(map[string]any)
			kind := entry["kind"].(string)
			if (req.Kind != "" && !strings.EqualFold(kind, req.Kind)) || !strings.HasPrefix(entry["object"].(string), kind+".") {
				return nil, badReply
			}
		}
	case domain.ReportOptions:
		if data["object"] != req.Object {
			return nil, badReply
		}
		for _, raw := range data[key].([]any) {
			entry := raw.(map[string]any)
			if (req.Object == "") != (entry["kind"] == "report") || (req.Object == "" && !strings.HasPrefix(entry["name"].(string), "Отчет.")) {
				return nil, badReply
			}
		}
	case domain.Report, domain.Relations:
		if data["object"] != req.Object || route == domain.Relations && data["relation"] != req.Relation {
			return nil, badReply
		}
	}
	items := data[key].([]any)
	if len(items) > req.Limit || (data["next_cursor"] != "" && (len(items) == 0 || data["next_cursor"] == req.Cursor)) {
		return nil, badReply
	}
	return data, nil
}
