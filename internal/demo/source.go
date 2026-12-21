package demo

import (
	_ "embed"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/source"
)

//go:embed returns.bsl
var returns string

// Deliberately independent of the current service revision. A schema update
// must invalidate even an otherwise readable module until it is re-exported.
func (d *Reader) Sources() *source.Index {
	if d.persona != "analyst" {
		return nil
	}
	trade := fixtures["demo_ut"]
	return source.New(domain.Context{Instance: trade.instance, User: trade.users["analyst"], Revision: "ut-v3"}, acceptance, "МодульОбъекта", returns)
}
