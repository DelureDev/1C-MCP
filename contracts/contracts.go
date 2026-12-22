// Package contracts embeds the wire definitions shared by the demo and the client.
package contracts

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"go.yaml.in/yaml/v3"
)

//go:embed mcp-tools-v1.json
var Tools []byte

//go:embed mcp-developer-v1.json
var DeveloperTools []byte

//go:embed onec-http-v1.openapi.yaml
var spec []byte

// Compile only the closed subset used by the HTTPS client. References
// stay local to the embedded document, even in a client with an empty cwd.
var schemas = sync.OnceValues(func() (map[string]*jsonschema.Resolved, error) {
	var api struct {
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(spec, &api); err != nil {
		return nil, err
	}
	defs := map[string]any{}
	for _, name := range []string{"WriteRejection", "WriteFields", "WriteRequest", "WriteResponse", "InfoResponse", "Info", "CallId", "InstanceId", "UserId", "SchemaRevision", "Limits",
		"SearchRequest", "SearchResponse", "Search", "MetadataItem", "DescribeRequest", "DescriptionResponse", "Description",
		"Member", "TypeInfo", "RelationsRequest", "RelationsResponse", "Relations", "ReportRequest", "ReportResponse", "Report",
		"ReportOptionsRequest", "ReportOptionsResponse", "RunReportRequest", "SnapshotRequest", "SnapshotResponse", "CancelReadRequest", "CancelReadResponse",
		"Snapshot", "SnapshotResult", "ReportOptions", "ReportPeriod", "ReportPath", "CancelRead",
		"TotalsRequest", "QueryRequest", "ValidationResponse", "ResultResponse", "Validation", "Result", "Column", "Issue", "Parameter", "ParameterValue", "Cell", "TextValue", "NumberValue", "DateValue", "BooleanValue", "ReferenceValue", "EmptyReference", "NullValue", "UndefinedValue"} {
		v, ok := api.Components.Schemas[name]
		if !ok {
			return nil, fmt.Errorf("missing schema %s", name)
		}
		defs[name] = v
	}
	result := map[string]*jsonschema.Resolved{}
	for _, name := range []string{"WriteRequest", "WriteResponse", "InfoResponse", "SearchRequest", "SearchResponse", "DescribeRequest", "DescriptionResponse", "RelationsRequest", "RelationsResponse", "ReportRequest", "ReportResponse",
		"ReportOptionsRequest", "ReportOptionsResponse", "RunReportRequest", "SnapshotRequest", "SnapshotResponse", "CancelReadRequest", "CancelReadResponse",
		"TotalsRequest", "QueryRequest", "ValidationResponse", "ResultResponse"} {
		raw, err := json.Marshal(map[string]any{"$defs": defs, "$ref": "#/$defs/" + name})
		if err != nil {
			return nil, err
		}
		raw = bytes.ReplaceAll(raw, []byte("#/components/schemas/"), []byte("#/$defs/"))
		var schema jsonschema.Schema
		if err = json.Unmarshal(raw, &schema); err != nil {
			return nil, err
		}
		result[name], err = schema.Resolve(nil)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
})

func Valid(name string, value any) bool {
	all, err := schemas()
	return err == nil && all[name] != nil && all[name].Validate(value) == nil
}
