package developer

import (
	"context"

	"onec-mcp/internal/domain"
)

type Input struct {
	Extension   string       `json:"extension_name,omitempty"`
	Baseline    string       `json:"baseline_job_id,omitempty"`
	Debug       *DebugInput  `json:"debug,omitempty"`
	Target      string       `json:"target_id,omitempty"`
	Request     string       `json:"request_id,omitempty"`
	Job         string       `json:"job_id,omitempty"`
	Workspace   string       `json:"workspace_id,omitempty"`
	Revision    string       `json:"revision,omitempty"`
	Plan        string       `json:"plan_id,omitempty"`
	PlanHash    string       `json:"plan_hash,omitempty"`
	Checks      []string     `json:"checks,omitempty"`
	Edits       []Edit       `json:"edits,omitempty"`
	Result      string       `json:"result_id,omitempty"`
	View        string       `json:"view,omitempty"`
	Module      string       `json:"module_id,omitempty"`
	Procedure   string       `json:"procedure,omitempty"`
	Filter      string       `json:"filter,omitempty"`
	OnlyUnbound bool         `json:"only_unbound,omitempty"`
	Offset      int          `json:"offset,omitempty"`
	Limit       int          `json:"limit,omitempty"`
	Kind        string       `json:"kind,omitempty"`
	Files       []SourceFile `json:"files,omitempty"`
	Project     string       `json:"project_id,omitempty"`
	Suite       string       `json:"suite_id,omitempty"`
	Artifact    string       `json:"artifact_id,omitempty"`
	ArtifactSHA string       `json:"artifact_sha256,omitempty"`
	Backup      string       `json:"backup_id,omitempty"`
	Restore     string       `json:"restore_id,omitempty"`
	CheckJob    string       `json:"check_job_id,omitempty"`
	Prepared    string       `json:"prepared_id,omitempty"`
	ApprovalSHA string       `json:"approval_sha256,omitempty"`
	FileIndex   *int         `json:"file_index,omitempty"`
	SourceSHA   string       `json:"source_sha256,omitempty"`
}

type Status struct {
	Reclaimed      int64         `json:"reclaimed_bytes,omitempty"`
	CleanupPending bool          `json:"cleanup_pending,omitempty"`
	Job            string        `json:"job_id"`
	Request        string        `json:"request_id"`
	Operation      string        `json:"operation"`
	State          string        `json:"state"`
	Phase          string        `json:"phase"`
	Verdict        string        `json:"verdict"`
	Effect         string        `json:"effect"`
	Workspace      string        `json:"workspace_id,omitempty"`
	Revision       string        `json:"revision,omitempty"`
	Parent         string        `json:"parent_revision,omitempty"`
	Plan           string        `json:"plan_id,omitempty"`
	Expires        int64         `json:"expires_unix,omitempty"`
	Bindings       string        `json:"bindings"`
	IssueCount     int           `json:"issue_count"`
	Steps          []Step        `json:"steps,omitempty"`
	Results        []string      `json:"result_ids,omitempty"`
	Error          *domain.Fault `json:"error,omitempty"`
	Kind           string        `json:"kind,omitempty"`
	Name           string        `json:"object_name,omitempty"`
	Project        string        `json:"project_id,omitempty"`
	SourceSHA      string        `json:"source_sha256,omitempty"`
	Artifact       string        `json:"artifact_id,omitempty"`
	ArtifactSHA    string        `json:"artifact_sha256,omitempty"`
	Suite          string        `json:"suite_id,omitempty"`
	Backup         string        `json:"backup_id,omitempty"`
	BackupSHA      string        `json:"backup_sha256,omitempty"`
	Restore        string        `json:"restore_id,omitempty"`
	RestoreSHA     string        `json:"restore_sha256,omitempty"`
	CheckJob       string        `json:"check_job_id,omitempty"`
	Prepared       string        `json:"prepared_id,omitempty"`
	SupportSHA     string        `json:"support_sha256,omitempty"`
	TestCount      int           `json:"test_count,omitempty"`
	FailedCount    int           `json:"failed_count,omitempty"`
	TestContext    string        `json:"suite_context,omitempty"`
	ApprovalSHA    string        `json:"approval_sha256,omitempty"`
	ExtensionUUID  string        `json:"extension_uuid,omitempty"`
	ExportSHA      string        `json:"export_sha256,omitempty"`
}

type Summary struct {
	Module  string `json:"module_id"`
	Symbols int    `json:"symbols"`
	Events  int    `json:"events"`
	Missing int    `json:"unbound"`
}

type Page struct {
	Workspace string             `json:"workspace_id"`
	Revision  string             `json:"revision"`
	Total     int                `json:"total"`
	Next      int                `json:"next_offset,omitempty"`
	Modules   []Summary          `json:"modules,omitempty"`
	Symbols   []Symbol           `json:"symbols,omitempty"`
	Events    []Event            `json:"events,omitempty"`
	Procedure *Symbol            `json:"procedure,omitempty"`
	Text      string             `json:"text,omitempty"`
	Issues    []Issue            `json:"issues,omitempty"`
	Diff      []Change           `json:"diff,omitempty"`
	PlanHash  string             `json:"plan_hash,omitempty"`
	Candidate string             `json:"candidate_sha256,omitempty"`
	Tests     []Measurement      `json:"tests,omitempty"`
	Metadata  []MetadataItem     `json:"metadata,omitempty"`
	Commands  []InheritedCommand `json:"inherited_commands,omitempty"`
	Files     []FileInfo         `json:"files,omitempty"`
}

type Backend interface {
	Tools() []string
	Call(context.Context, string, Input) (any, *domain.Fault)
}
