package developer

import (
	"regexp"
	"strconv"
	"strings"
)

// Never forward Designer logs, snippets or arbitrary diagnostics. Even a parse
// error can contain source code, credentials or outside-scope object names.
var (
	location       = regexp.MustCompile(`^\{([\pL\p{Nd}_.]+)\(([0-9]{1,7}),([0-9]{1,6})\)\}:\s*`)
	handlerFailure = regexp.MustCompile(`^([\pL\p{Nd}_.]+)\s+Отсутствует обработчик:\s*[^"]*["]([\pL\p{Nd}_]+)["]`)
	contextLabel   = regexp.MustCompile(`\(Проверка:\s*(Сервер|Тонкий клиент|Внешнее соединение)\)\s*$`)
)

func resolveLocation(scopes []string, s string) string {
	for _, key := range scopes {
		spec, _ := parseScope(key)
		if s == key || s == key+".Форма" && spec.XML != "" || s == key+".Модуль" && strings.HasPrefix(key, "ОбщийМодуль.") {
			return key
		}
	}
	return ""
}

func checkOutcome(c config, step Step, text string) (Step, []Issue, *fault) {
	if step.Exit != 0 && step.Exit != 101 {
		return step, nil, platformFailure
	}
	if text == "" {
		return step, nil, incomplete
	}
	var issues []Issue
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		issue := Issue{Source: step.Kind}
		switch {
		case handlerFailure.MatchString(line):
			parts := handlerFailure.FindStringSubmatch(line)
			issue.Code = "HANDLER_MISSING"
			issue.Module = resolveLocation(c.Scopes, parts[1])
			if ident.MatchString(parts[2]) {
				issue.Handler = parts[2]
			}
		case location.MatchString(line):
			parts := location.FindStringSubmatch(line)
			issue.Code = "BSL_SYNTAX"
			issue.Module = resolveLocation(c.Scopes, parts[1])
			issue.Line, _ = strconv.Atoi(parts[2])
			issue.Column, _ = strconv.Atoi(parts[3])
			if i+1 < len(lines) {
				if label := contextLabel.FindStringSubmatch(lines[i+1]); label != nil {
					issue.Context = label[1]
				}
			}
		default:
			continue
		}
		if issue.Module == "" {
			step.Outside++
			continue
		}
		if len(issues) >= 4096 {
			return step, nil, incomplete
		}
		issues = append(issues, issue)
	}
	if step.Exit == 0 {
		good := step.Kind == "configuration" && (text == "Ошибок не обнаружено" || text == "Ошибок не обнаружено.") ||
			step.Kind == "modules" && text == "Синтаксических ошибок не обнаружено!"
		if !good || len(issues) > 0 || step.Outside != 0 {
			return step, nil, incomplete
		}
		step.Status = "passed"
	} else {
		step.Status = "failed"
		if len(issues) == 0 && step.Outside == 0 {
			issues = append(issues, Issue{Code: "DESIGNER_DIAGNOSTIC", Source: step.Kind})
		}
	}
	return step, issues, nil
}
