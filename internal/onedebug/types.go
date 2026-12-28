// Package onedebug implements a deliberately restricted client for the native
// 1C HTTP debugger. It never starts processes, launches infobases or evaluates
// caller-supplied expressions. See docs/debugger.md before enabling it.
package onedebug

import "time"

type Config struct {
	Endpoint      string
	InfoBaseAlias string
	Modules       []Module
	// Lease is the maximum time without a caller operation before rescue/detach.
	// Zero selects 60 seconds; permitted range is 1 second to 2 minutes.
	Lease time.Duration
}

// Module contains native identities from the matching configuration export.
// ConfigModule, ExtensionModule and explicitly mapped local ExtMDModule modules
// with object/property UUIDs are allowed. URL must use the native file://D:/...
// convention for external files; it is an identity, never fetched by this client.
type Module struct {
	Type          string `json:"type"`
	URL           string `json:"url,omitempty"`
	ExtensionName string `json:"extension_name,omitempty"`
	ObjectID      string `json:"object_id"`
	PropertyID    string `json:"property_id"`
	ExtID         int    `json:"ext_id,omitempty"`
	Version       string `json:"version,omitempty"`
}

type Selection struct {
	TargetID           string `json:"target_id"`
	SessionID          string `json:"session_id"`
	InfoBaseInstanceID string `json:"infobase_instance_id"`
}

type Target struct {
	Selection
	InfoBaseAlias string `json:"infobase_alias"`
	SessionNumber int    `json:"session_number"`
	Type          string `json:"type"`
}

type Breakpoint struct {
	Module Module `json:"module"`
	Line   int    `json:"line"`
}
type Frame struct {
	Index        int    `json:"index"`
	Module       Module `json:"module"`
	Line         int    `json:"line"`
	Presentation string `json:"presentation"`
}
type Variable struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Readable bool   `json:"readable"`
}
type Action string

const (
	StepOver Action = "Step"
	StepIn   Action = "StepIn"
	StepOut  Action = "StepOut"
	Continue Action = "Continue"
)

// Event never contains data for an unselected target or an unapproved module.
type Event struct {
	Kind     string  `json:"kind"`
	TargetID string  `json:"target_id,omitempty"`
	Frames   []Frame `json:"frames,omitempty"`
	// Detail is a local diagnostic, never a raw debugger response.
	Detail string `json:"detail,omitempty"`
}
