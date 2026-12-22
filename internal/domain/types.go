package domain

import (
	"crypto/rand"
	"fmt"
	"time"
)

// InfoTimeout allows IIS to open a cold file infobase before a tool runs.
const InfoTimeout = 15 * time.Second

// IDs are correlation values. Neither a profile nor a call ID authorizes access.
func CallID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type Base struct {
	ID    string `json:"base_id"`
	Label string `json:"label"`
}

type Binding struct {
	Base
	Instance string `json:"expected_instance"`
	User     string `json:"expected_user"`
}

type Limits struct {
	SnapshotRows        int  `json:"max_snapshot_rows,omitempty"`
	SnapshotBytes       int  `json:"max_snapshot_bytes,omitempty"`
	SnapshotTimeout     int  `json:"snapshot_timeout_seconds,omitempty"`
	Sources             *int `json:"max_sources,omitempty"`
	Joins               *int `json:"max_joins,omitempty"`
	SubqueryDepth       *int `json:"max_subquery_depth,omitempty"`
	QueryTimeoutSeconds *int `json:"query_timeout_seconds,omitempty"`
	Rows                int  `json:"max_rows"`
	Columns             int  `json:"max_columns"`
	Bytes               int  `json:"max_response_bytes"`
	QueryChars          int  `json:"max_query_chars"`
	Parameters          int  `json:"max_parameters"`
	PageSize            int  `json:"max_page_size"`
}

type Extension struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Database is the only subset of /info returned by get_database_info.
type Database struct {
	API        string      `json:"api_version"`
	CFE        string      `json:"cfe_version"`
	Revision   string      `json:"schema_revision"`
	Config     string      `json:"configuration"`
	Version    string      `json:"configuration_version"`
	Platform   string      `json:"platform_version"`
	Extensions []Extension `json:"extensions"`
	Complete   bool        `json:"extensions_complete"`
	Timezone   string      `json:"base_timezone"`
}

type Info struct {
	SnapshotEngine string `json:"snapshot_engine,omitempty"`
	Database
	Instance   string   `json:"instance_id"`
	User       string   `json:"user_id"`
	Operations []string `json:"operations"`
	References []string `json:"reference_kinds"`
	Limits     Limits   `json:"limits"`
	Scope      string   `json:"scope"`
}

type Response struct {
	OK     bool   `json:"ok"`
	CallID string `json:"call_id"`
	Data   Info   `json:"data"`
}

type Fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (f *Fault) Error() string { return f.Code + ": " + f.Message }

// Only these fixed diagnostics cross the MCP boundary. Never relay an HTTP body.
var (
	WriteUnknown     = &Fault{"WRITE_UNKNOWN", "Результат записи неизвестен. Проверьте get_change_status с прежним request_id. Не повторяйте запись автоматически."}
	WriteConflict    = &Fault{"WRITE_CONFLICT", "Изменились версия, состояние объекта или контекст. Проверьте также, не использован ли request_id с другими данными."}
	Invalid          = &Fault{"INVALID_REQUEST", "Проверьте параметры инструмента."}
	Unavailable      = &Fault{"BASE_UNAVAILABLE", "База недоступна в этом профиле."}
	Changed          = &Fault{"CONTEXT_CHANGED", "Изменился экземпляр базы или пользователь. Проверьте привязку."}
	Version          = &Fault{"VERSION_MISMATCH", "Версия API расширения несовместима с сервером."}
	Transport        = &Fault{"CONNECTION_FAILED", "Не удалось подключиться к сервису."}
	Timeout          = &Fault{"TIMEOUT", "Сервис не ответил вовремя."}
	TLS              = &Fault{"TLS_ERROR", "Не удалось проверить сертификат сервиса."}
	Auth             = &Fault{"AUTH_REQUIRED", "Проверьте учётную запись."}
	Denied           = &Fault{"ACCESS_DENIED", "У пользователя нет права на вызов сервиса."}
	Missing          = &Fault{"NOT_AVAILABLE", "Запрошенный объект, схема или метод недоступны."}
	BadReply         = &Fault{"INVALID_RESPONSE", "Ответ сервиса не соответствует контракту."}
	TooLarge         = &Fault{"LIMIT_EXCEEDED", "Ответ сервиса превышает допустимый размер."}
	InvalidQuery     = &Fault{"INVALID_QUERY", "Запрос отклонён. Проверьте текст и параметры через validate_query."}
	ExecutionUnknown = &Fault{"EXECUTION_UNKNOWN", "Результат исполнения неизвестен. Не повторяйте запрос автоматически."}
	Busy             = &Fault{"BUSY", "Сервис занят."}
)
