package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/source"
)

const (
	Validate       = "validate_query"
	Execute        = "execute_query"
	Sample         = "get_sample_data"
	ObjectData     = "get_object_data"
	Statistics     = "get_statistics"
	Movements      = "get_document_movements"
	ListMetadata   = "list_metadata"
	SearchMetadata = "search_metadata"
	DescribeObject = "describe_object"
	Relations      = "get_relations"
	Recorders      = "get_register_recorders"
	ListReports    = "list_reports"
	DescribeReport = "describe_report"
	ReportSchema   = "get_report_schema"
	SearchCode     = "search_code"
	Module         = "get_module"
	Procedure      = "get_procedure"
)

var routes = map[string]domain.Route{
	Validate: domain.Validate, Execute: domain.Execute, Sample: domain.Execute, ObjectData: domain.Execute, Statistics: domain.Execute, Movements: domain.Execute,
	ListMetadata: domain.Search, SearchMetadata: domain.Search, DescribeObject: domain.Describe,
	Relations: domain.Relations, Recorders: domain.Relations,
	ListReports: domain.Search, DescribeReport: domain.Describe, ReportSchema: domain.Report,
}

type MetadataReader interface {
	Read(context.Context, string, string, domain.Info, domain.Route, map[string]any) (map[string]any, *domain.Fault)
}

func enabled(name string, info domain.Info, status string) bool {
	if route, ok := routes[name]; ok {
		return slices.Contains(info.Operations, route.Operation)
	}
	switch name {
	case SearchCode, Module, Procedure:
		return status == "ready"
	case Info, Capabilities, Permissions, List:
		return true
	}
	return false
}

func (s *Service) capabilities(info domain.Info) map[string]any {
	status := s.index.Status(info)
	tools := slices.DeleteFunc(s.Tools(), func(t string) bool { return !enabled(t, info, status) })
	return map[string]any{"tools": tools, "limits": info.Limits, "reference_kinds": info.References,
		"source_status": status, "report_schema_available": slices.Contains(tools, ReportSchema), "demo": !s.live}
}

// The MCP schema was checked before dispatch. Construct only known HTTP
// operations. No connection details or free-form paths cross the boundary.
func (s *Service) discover(ctx context.Context, id, tool, base string, info domain.Info, args map[string]any) (map[string]any, *domain.Fault) {
	if !enabled(tool, info, s.index.Status(info)) {
		if _, ok := routes[tool]; !ok {
			return nil, domain.SourceUnavailable
		}
		return nil, domain.Denied
	}
	r, ok := s.reader.(MetadataReader)
	if !ok {
		return nil, domain.Missing
	}
	body := map[string]any{}
	for key, v := range args {
		if key != "base_id" {
			body[key] = v
		}
	}
	switch tool {
	case Sample, ObjectData, Statistics, Movements:
		return readTemplate(ctx, r, id, tool, base, info, body)
	case ListMetadata:
		body["text"] = ""
	case ListReports:
		body["kind"] = "Отчет"
	case DescribeReport, ReportSchema:
		name, _ := args["object"].(string)
		if !strings.HasPrefix(name, "Отчет.") {
			return nil, domain.Missing
		}
	case Recorders:
		body["relation"] = "recorders"
	case SearchCode, Module, Procedure:
		var req source.Request
		raw, err := json.Marshal(body)
		if err != nil || json.Unmarshal(raw, &req) != nil {
			return nil, domain.Invalid
		}
		// Recheck the object's visibility in the same authenticated context before
		// disclosing any code. The local grant alone does not give access to 1C.
		if _, fault := r.Read(ctx, base, id, info, domain.Describe, map[string]any{"object": s.index.Object, "limit": 1, "cursor": ""}); fault != nil {
			return nil, domain.SourceUnavailable
		}
		return s.index.Read(info, tool, req)
	}
	return r.Read(ctx, base, id, info, routes[tool], body)
}
