// Package developer operates only on private, offline copies of a file infobase.
// It never connects to a published application or runs user-supplied commands.
package developer

import (
	"crypto/sha256"
	"encoding/hex"

	"onec-mcp/internal/domain"
)

type fault = domain.Fault

var (
	invalid        = domain.Invalid
	denied         = &fault{Code: "DEV_DENIED", Message: "Действие или объект недоступен в этом профиле разработки."}
	stale          = &fault{Code: "STALE_PLAN", Message: "Изменился исходный текст, снимок или план. Обновите состояние и просмотрите изменения заново."}
	unsafeEdit     = &fault{Code: "UNSAFE_EDIT", Message: "Нужна однозначная правка целой процедуры или одной привязки события."}
	missingHandler = &fault{Code: "HANDLER_MISSING", Message: "После правки остаётся событие без однозначного обработчика. Сверьте события и процедуры формы."}
	malformed      = &fault{Code: "INVALID_SOURCE", Message: "Выгрузка не соответствует разрешённой структуре, содержит неоднозначные узлы или неполный код."}
	duplicateID    = &fault{Code: "DUPLICATE_UUID", Message: "Идентификатор метаданных использован повторно. Проверьте выгрузку."}
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type tree map[string][]byte
type scope struct{ Export, BSL, XML, Meta string }
type module struct {
	Events  []Event
	Symbols []Symbol
	source  []byte
	newline string
}
type Event struct {
	ID         string `json:"event_id"`
	Name       string `json:"event"`
	Control    string `json:"control"`
	Handler    string `json:"handler"`
	Bound      bool   `json:"bound"`
	Line       int    `json:"line"`
	start, end int
}
type Symbol struct {
	Name       string `json:"procedure"`
	Kind       string `json:"kind"`
	Directive  string `json:"directive,omitempty"`
	Start      int    `json:"start_line"`
	End        int    `json:"end_line"`
	SHA        string `json:"expected_sha256"`
	start, end int
}

type Edit struct {
	Kind            string `json:"kind"`
	Module          string `json:"module_id"`
	Procedure       string `json:"procedure,omitempty"`
	SHA             string `json:"expected_sha256,omitempty"`
	NewText         string `json:"new_text,omitempty"`
	EventID         string `json:"event_id,omitempty"`
	ExpectedHandler string `json:"expected_handler,omitempty"`
	Handler         string `json:"handler,omitempty"`
}
type Change struct {
	Kind   string `json:"kind"`
	Module string `json:"module_id"`
	Member string `json:"member"`
	Line   int    `json:"line"`
	Before string `json:"before"`
	After  string `json:"after"`
}
