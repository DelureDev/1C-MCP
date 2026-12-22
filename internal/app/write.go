package app

import (
	"context"
	"onec-mcp/internal/domain"
	"slices"
)

const (
	WritePolicy   = "get_write_policy"
	PreviewChange = "preview_change"
	ApplyChange   = "apply_change"
	ChangeStatus  = "get_change_status"
)

func IsWriteTool(t string) bool {
	return t == WritePolicy || t == PreviewChange || t == ApplyChange || t == ChangeStatus
}
func (s *Service) WritesEnabled() bool {
	r, ok := s.reader.(interface{ WritesEnabled() bool })
	return s.live && ok && r.WritesEnabled()
}
func (s *Service) write(ctx context.Context, id, tool, base string, i domain.Info, args map[string]any) (map[string]any, *domain.Fault) {
	if !s.WritesEnabled() || !slices.Contains(i.Operations, "write") {
		return nil, domain.Denied
	}
	r, ok := s.reader.(interface {
		Write(context.Context, string, string, domain.Info, map[string]any) (map[string]any, *domain.Fault)
	})
	if !ok {
		return nil, domain.Denied
	}
	body := map[string]any{}
	for k, v := range args {
		if k != "base_id" {
			body[k] = v
		}
	}
	body["mode"] = map[string]string{WritePolicy: "policy", PreviewChange: "preview", ApplyChange: "apply", ChangeStatus: "status"}[tool]
	data, fault := r.Write(ctx, base, id, i, body)
	if fault == nil && tool == ApplyChange && data["state"] == "rejected" {
		for _, raw := range data["issues"].([]any) {
			issue := raw.(map[string]any)
			issue["hint"] = diagnosticHint(issue["code"].(string))
		}
	}
	return data, fault
}

func diagnosticHint(code string) string {
	correction := map[string]string{
		"REQUIRED":          "Проверьте заполнение обязательных реквизитов.",
		"INVALID_VALUE":     "Проверьте допустимость значения и тип реквизита.",
		"PRICE_LIMIT":       "Проверьте цену и действующие ограничения.",
		"PAYMENT_SCHEDULE":  "Сверьте число этапов графика с соглашением и утверждёнными условиями оплаты.",
		"PAYMENT_DATE":      "Прочитайте доступные заказ и соглашение. Сравните ДатаПлатежа с датой заказа и Сдвиг из утверждённых условий. Проверьте фактический график, не меняя условия оплаты.",
		"VAT_RATE":          "Проверьте ставку НДС и настройки налогообложения.",
		"BUSINESS_RULE":     "Проверьте бизнес-правила объекта.",
		"VALIDATION_FAILED": "Проверьте реквизиты и правила проверки объекта.",
		"WRITE_FAILED":      "Проверьте условия записи объекта.",
	}[code]
	return "Диагностика по сообщениям 1С, включая предупреждения. Причина требует проверки. " + correction + " Не угадывайте значения. После исправления выполните новый preview_change и используйте новый request_id."
}
