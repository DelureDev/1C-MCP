// Package app is the authorization and projection boundary shared by MCP and doctor.
package app

import (
	"context"
	"slices"
	"time"

	"onec-mcp/internal/analysis"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/source"
)

const (
	List         = "list_bases"
	Info         = "get_database_info"
	Capabilities = "get_capabilities"
	Permissions  = "get_permissions"
)

func Tools() []string {
	return []string{List, Info, Capabilities, Permissions, ListMetadata, SearchMetadata, DescribeObject, Relations, Recorders, ListReports, DescribeReport, ReportSchema, SearchCode, Module, Procedure, Validate, Execute, Sample, ObjectData, TablePart, Statistics, Movements}
}

type Reader interface {
	Info(context.Context, string, string) (domain.Info, *domain.Fault)
}

type Service struct {
	reads    *analysis.Store
	live     bool
	bindings []domain.Binding
	reader   Reader
	index    *source.Index
	sources  *source.Set
}

func New(p profile.Profile, r Reader) *Service {
	service := &Service{bindings: slices.Clone(p.Bases), reader: r}
	if local, ok := r.(interface{ Sources() *source.Index }); ok {
		service.index = local.Sources()
	}
	if p.Format == profile.LiveFormat {
		service.live = true
		if ar, ok := r.(interface {
			analysis.Reader
			AnalysisEnabled() bool
		}); ok && ar.AnalysisEnabled() {
			service.reads = analysis.New(ar)
		}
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
	if s.reads != nil && analysis.IsTool(tool) && tool != analysis.Start && tool != analysis.Report && tool != analysis.Options {
		// During execution the status endpoint must not queue behind a serialized
		// file publication. Control rechecks the context before disclosing data.
		data, f := s.reads.Control(ctx, tool, base, args)
		result.OK, result.Error = f == nil, f
		if result.OK {
			result.Data = data
		}
		return result
	}
	infoCtx, cancelInfo := context.WithTimeout(ctx, domain.InfoTimeout)
	info, fault := s.reader.Info(infoCtx, base, result.CallID)
	cancelInfo()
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
	// Templates may perform several operations after the identity check.
	// A shorter caller deadline still applies to both stages.
	budget := 10 * time.Second
	if s.live && (tool == Validate || tool == Execute) && info.Limits.QueryTimeoutSeconds != nil {
		seconds := *info.Limits.QueryTimeoutSeconds
		if seconds >= 1 && seconds <= 60 {
			budget = time.Duration(seconds) * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	result.OK = true
	switch tool {
	case Info:
		result.Data = struct {
			domain.Database
			Binding string `json:"binding"`
			Demo    bool   `json:"demo"`
		}{info.Database, "verified", !s.live}
	case Capabilities:
		result.Data = s.capabilities(ctx, base, info)
	case analysis.Start, analysis.Report:
		data, f := s.reads.Start(ctx, tool, base, info, args)
		result.OK, result.Error = f == nil, f
		if result.OK {
			result.Data = data
		}
	case WritePolicy, PreviewChange, ApplyChange, ChangeStatus:
		result.Data, result.Error = s.write(ctx, result.CallID, tool, base, info, args)
		result.OK = result.Error == nil
	case Permissions:
		// 1C reports rights independently of the tools implemented by this build.
		rights := map[string]any{"operations": slices.Clone(info.Operations), "scope": info.Scope, "read_only": !s.WritesEnabled() || !slices.Contains(info.Operations, "write"),
			"can_execute_query": enabled(Execute, info, ""), "demo": !s.live}
		if s.SourcesEnabled() {
			status, _ := s.sourceStatus(ctx, base, info)
			rights["can_read_source"] = status == "ready"
		}
		result.Data = rights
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
	tools := ConfiguredTools(s.QueriesEnabled(), s.WritesEnabled(), s.AnalysisEnabled(), s.reads.ExportEnabled())
	if s.SourcesEnabled() {
		tools = append(tools, source.Tools()...)
	}
	return tools
}

// EnableSources is called once before the stdio transport starts.
func (s *Service) EnableSources(paths []string) {
	if s.live {
		s.sources = source.Open(paths)
	}
}
func (s *Service) SourcesEnabled() bool { return s.sources != nil }

func (s *Service) AnalysisEnabled() bool { return s.reads != nil }

func (s *Service) EnableExport(path string) error {
	if s.reads == nil {
		return domain.Denied
	}
	return s.reads.EnableExport(path)
}

func (s *Service) Close() {
	if s.reads != nil {
		s.reads.Close()
	}
}

func ConfiguredTools(queries, writes, reads, export bool) []string {
	tools := LiveTools(queries || reads, writes)
	if reads {
		tools = append(tools, analysis.Tools(export)...)
	}
	return tools
}

// LiveTools is shared by the server and generated client permission lists.
func LiveTools(queries, writes bool) []string {
	tools := []string{List, Info, Capabilities, Permissions, ListMetadata, SearchMetadata,
		DescribeObject, Relations, Recorders, ListReports, DescribeReport, ReportSchema}
	if queries {
		tools = append(tools, Validate, Execute, Sample, ObjectData, TablePart, Statistics, Movements, Totals)
	}
	if writes {
		tools = append(tools, WritePolicy, PreviewChange, ApplyChange, ChangeStatus)
	}
	return tools
}
