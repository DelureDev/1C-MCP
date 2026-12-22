package domain

// Route fixes the method, request and response types independently of model input.
type Route struct {
	Path, Operation, Request, Response string
}

var (
	Search            = Route{"/metadata/search", "metadata.search", "SearchRequest", "SearchResponse"}
	Describe          = Route{"/metadata/describe", "metadata.describe", "DescribeRequest", "DescriptionResponse"}
	Relations         = Route{"/metadata/relations", "metadata.relations", "RelationsRequest", "RelationsResponse"}
	Report            = Route{"/reports/schema", "reports.schema", "ReportRequest", "ReportResponse"}
	Validate          = Route{"/query/validate", "query.validate", "QueryRequest", "ValidationResponse"}
	Totals            = Route{"/query/execute", "query.execute", "TotalsRequest", "ResultResponse"}
	Execute           = Route{"/query/execute", "query.execute", "QueryRequest", "ResultResponse"}
	SourceUnavailable = &Fault{"SOURCE_UNAVAILABLE", "Нет доступных исходников этой ревизии."}
)

func Routes() []Route { return []Route{Search, Describe, Relations, Report, Validate, Execute} }

type Page struct {
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor"`
}

// Request is populated only from the fields declared for the selected route.
type Request struct {
	Page
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Object   string `json:"object"`
	Relation string `json:"relation"`
}

type MetadataItem struct {
	Object  string `json:"object"`
	Kind    string `json:"kind"`
	Synonym string `json:"synonym"`
}
type TypeInfo struct {
	Types    []string `json:"types"`
	Complete bool     `json:"types_complete"`
	Targets  []string `json:"reference_targets"`
}
type Member struct {
	Kind    string   `json:"kind"`
	Path    string   `json:"path"`
	Synonym string   `json:"synonym"`
	Type    TypeInfo `json:"type_info"`
	Access  string   `json:"access"`
}
type Edge struct {
	Object string `json:"object"`
	Path   string `json:"path"`
}
type ReportItem struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Context struct {
	Instance, User, Revision string
}

func (i Info) Context() Context { return Context{i.Instance, i.User, i.Revision} }
