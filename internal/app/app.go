// Package app is the authorization and projection boundary shared by MCP and doctor.
package app

import (
	"context"
	"onec-mcp/internal/source"
	"slices"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

const (
	List         = "list_bases"
	Info         = "get_database_info"
	Capabilities = "get_capabilities"
	Permissions  = "get_permissions"
)

func Tools() []string {
	return []string{List, Info, Capabilities, Permissions, ListMetadata, SearchMetadata, DescribeObject, Relations, Recorders, ListReports, DescribeReport, ReportSchema, SearchCode, Module, Procedure, Validate, Execute, Sample, ObjectData, Statistics, Movements}
}

type Reader interface {
	Info(context.Context, string, string) (domain.Info, *domain.Fault)
}

type Service struct {
	live     bool
	bindings []domain.Binding
	reader   Reader
	index    *source.Index
}

func New(p profile.Profile, r Reader) *Service {
	service := &Service{bindings: slices.Clone(p.Bases), reader: r}
	if local, ok := r.(interface{ Sources() *source.Index }); ok {
		service.index = local.Sources()
	}
	if p.Format == profile.LiveFormat {
		service.live = true
		for _, b := range p.LiveBases {
			service.bindings = append(service.bindings, b.Binding)
		}
	}
	return service
}

type Result struct {
	OK     bool          `json:"ok"`
	CallID string        `json:"call_id"`
	Base   string        `json:"base_id,omitempty"`
	Data   any           `json:"data,omitempty"`
	Error  *domain.Fault `json:"error,omitempty"`
}

func (s *Service) Call(ctx context.Context, tool, base string) Result {
	return s.Invoke(ctx, tool, map[string]any{"base_id": base})
}

func (s *Service) Invoke(ctx context.Context, tool string, args map[string]any) Result {
	base, _ := args["base_id"].(string)
	result := Result{CallID: domain.CallID()}
	if tool == List && base == "" {
		bases := make([]domain.Base, 0, len(s.bindings))
		for _, b := range s.bindings {
			bases = append(bases, b.Base)
		}
		result.OK = true
		result.Data = map[string]any{"bases": bases}
		return result
	}
	if base == "" || tool == List || ((tool == Validate || tool == Execute) && args["query"] == nil) || !slices.Contains(s.Tools(), tool) {
		result.Error = domain.Invalid
		return result
	}
	idx := slices.IndexFunc(s.bindings, func(b domain.Binding) bool { return b.ID == base })
	if idx < 0 {
		result.Error = domain.Unavailable
		return result
	}
	b := s.bindings[idx]
	result.Base = base
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, fault := s.reader.Info(ctx, base, result.CallID)
	if fault != nil {
		result.Error = fault
		return result
	}
	if info.API != "1.0" {
		result.Error = domain.Version
		return result
	}
	if info.User != b.User || info.Instance != b.Instance || info.User == "" || info.Instance == "" {
		result.Error = domain.Changed
		return result
	}
	result.OK = true
	switch tool {
	case Info:
		result.Data = struct {
			domain.Database
			Binding string `json:"binding"`
			Demo    bool   `json:"demo"`
		}{info.Database, "verified", !s.live}
	case Capabilities:
		result.Data = s.capabilities(info)
	case Permissions:
		// 1C reports rights independently of the tools implemented by this build.
		result.Data = map[string]any{"operations": slices.Clone(info.Operations), "scope": info.Scope, "read_only": true,
			"can_execute_query": enabled(Execute, info, ""), "demo": !s.live}
	default:
		data, problem := s.discover(ctx, result.CallID, tool, base, info, args)
		if problem != nil {
			result.OK = false
			result.Error = problem
			return result
		}
		result.Data = data
	}
	return result
}

func (s *Service) Live() bool { return s.live }
func (s *Service) QueriesEnabled() bool {
	r, ok := s.reader.(interface{ QueriesEnabled() bool })
	return ok && r.QueriesEnabled()
}

func (s *Service) Tools() []string {
	if !s.live {
		return Tools()
	}
	return LiveTools(s.QueriesEnabled())
}

// LiveTools is shared by the server and generated client permission lists.
func LiveTools(queries bool) []string {
	tools := []string{List, Info, Capabilities, Permissions, ListMetadata, SearchMetadata,
		DescribeObject, Relations, Recorders, ListReports, DescribeReport, ReportSchema}
	if queries {
		tools = append(tools, Validate, Execute, Sample, ObjectData, Statistics, Movements)
	}
	return tools
}
