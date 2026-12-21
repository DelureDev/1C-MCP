// Package query interprets a bounded, read-only subset of the 1C query language.
package query

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Value struct {
	Type   string `json:"type"`
	Value  any    `json:"value,omitempty"`
	Object string `json:"object,omitempty"`
	ID     string `json:"id,omitempty"`
}
type Table struct {
	Fields map[string]string
	Rows   []map[string]Value
}
type Parameter struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
}
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type node struct {
	op, name, typ string
	val           Value
	args          []*node
}
type ordering struct {
	index int
	desc  bool
}
type Plan struct {
	Source               string
	Fields, Names, Types []string
	selectExpr, group    []*node
	where                *node
	order                []ordering
	limit                int
	aggregate            bool
}
type token struct{ text, kind string }
type parser struct {
	ts       []token
	i, depth int
	issue    *Issue
	params   map[string]Value
	used     map[string]bool
	fields   map[string]string
	alias    string
	plan     *Plan
}

func upper(s string) string { return strings.ToUpper(s) }
func (p *parser) fail(code string) {
	if p.issue == nil {
		messages := map[string]string{
			"UNKNOWN_OR_FORBIDDEN": "Источник или поле недоступны. Сверьте имена и пути с описанием объекта.",
			"PARAMETER":            "Проверьте имена, типы и значения параметров. Каждый параметр должен использоваться.",
			"READ_POLICY":          "Разрешена только одна выборка ВЫБРАТЬ РАЗРЕШЕННЫЕ.",
			"SYNTAX":               "Проверьте синтаксис одной выборки, псевдонимы КАК и скобки.",
			"LIMIT":                "Превышено ограничение размера или сложности запроса.",
			"UNSUPPORTED":          "Проверьте типы, группировки и сортировку. Поддержана одна таблица, без соединений и подзапросов.",
		}
		p.issue = &Issue{code, messages[code]}
	}
}
func lex(s string) ([]token, *Issue) {
	r := []rune(s)
	out := []token{}
	add := func(t, k string) { out = append(out, token{t, k}) }
	if len(r) > 32768 {
		return nil, &Issue{"LIMIT", "Слишком длинный запрос"}
	}
	for i := 0; i < len(r); {
		c := r[i]
		if unicode.IsSpace(c) {
			i++
			continue
		}
		start := i
		switch {
		case unicode.IsLetter(c) || c == '_':
			i++
			for i < len(r) && (unicode.IsLetter(r[i]) || unicode.IsDigit(r[i]) || r[i] == '_') {
				i++
			}
			add(string(r[start:i]), "id")
		case unicode.IsDigit(c):
			i++
			for i < len(r) && unicode.IsDigit(r[i]) {
				i++
			}
			if i < len(r) && r[i] == '.' {
				i++
				for i < len(r) && unicode.IsDigit(r[i]) {
					i++
				}
			}
			add(string(r[start:i]), "number")
		case c == '"':
			i++
			var b strings.Builder
			closed := false
			for i < len(r) {
				if r[i] == '"' {
					i++
					if i < len(r) && r[i] == '"' {
						b.WriteRune('"')
						i++
						continue
					}
					closed = true
					break
				}
				b.WriteRune(r[i])
				i++
			}
			if !closed {
				return nil, &Issue{"SYNTAX", "Незавершённая строка"}
			}
			add(b.String(), "string")
		case strings.ContainsRune("(),.+-*&=<> ", c):
			i++
			if i < len(r) && ((c == '<' && (r[i] == '>' || r[i] == '=')) || (c == '>' && r[i] == '=')) {
				i++
			}
			add(string(r[start:i]), "symbol")
		default:
			return nil, &Issue{"SYNTAX", "Недопустимый символ"}
		}
		if len(out) > 4096 {
			return nil, &Issue{"LIMIT", "Слишком много лексем"}
		}
	}
	return append(out, token{"", "eof"}), nil
}
func (p *parser) peek() string { return upper(p.ts[p.i].text) }
func (p *parser) take(s string) bool {
	if p.ts[p.i].kind != "string" && p.ts[p.i].kind != "number" && p.peek() == s {
		p.i++
		return true
	}
	return false
}
func (p *parser) need(s string) {
	if !p.take(s) {
		p.fail("SYNTAX")
	}
}
func (p *parser) ident() string {
	if p.ts[p.i].kind != "id" {
		p.fail("SYNTAX")
		return ""
	}
	s := p.ts[p.i].text
	p.i++
	if !validName(s) {
		p.fail("LIMIT")
	}
	return s
}
func (p *parser) path() string {
	s := p.ident()
	for p.take(".") {
		s += "." + p.ident()
	}
	return s
}
func literal(v Value) *node { return &node{op: "literal", typ: v.Type, val: v} }

// An aggregate name can also be a field or an ORDER BY alias.
func (p *parser) function(name string) bool {
	if p.ts[p.i].kind != "id" || p.peek() != name || p.ts[p.i+1] != (token{"(", "symbol"}) {
		return false
	}
	p.i += 2
	return true
}
func (p *parser) expr(min int) *node {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 64 || p.issue != nil {
		p.fail("LIMIT")
		return literal(Value{Type: "number", Value: "0"})
	}
	var n *node
	t := p.ts[p.i]
	switch {
	case p.take("НЕ"):
		n = &node{op: "НЕ", args: []*node{p.expr(3)}}
	case p.take("-"):
		n = &node{op: "neg", args: []*node{p.expr(6)}}
	case p.take("("):
		n = p.expr(1)
		p.need(")")
	case p.take("&"):
		name := upper(p.ident())
		v, ok := p.params[name]
		if !ok {
			p.fail("PARAMETER")
		}
		p.used[name] = true
		n = literal(v)
		n.name = name
	case t.kind == "string" || t.kind == "number":
		p.i++
		n = literal(Value{Type: t.kind, Value: t.text})
	case p.take("ИСТИНА"):
		n = literal(Value{Type: "boolean", Value: true})
	case p.take("ЛОЖЬ"):
		n = literal(Value{Type: "boolean", Value: false})
	case p.take("ВЫБОР"):
		n = &node{op: "case"}
		for p.take("КОГДА") {
			c := p.expr(1)
			p.need("ТОГДА")
			v := p.expr(1)
			n.args = append(n.args, c, v)
		}
		if len(n.args) == 0 {
			p.fail("SYNTAX")
		}
		p.need("ИНАЧЕ")
		n.args = append(n.args, p.expr(1))
		p.need("КОНЕЦ")
	case p.function("СУММА"):
		n = &node{op: "sum", args: []*node{p.expr(1)}}
		p.need(")")
	case p.function("КОЛИЧЕСТВО"):
		p.need("*")
		p.need(")")
		n = &node{op: "count"}
	case t.kind == "id":
		n = &node{op: "field", name: p.path()}
	default:
		p.fail("SYNTAX")
		n = literal(Value{Type: "number", Value: "0"})
	}
	for p.issue == nil {
		if p.ts[p.i].kind == "string" || p.ts[p.i].kind == "number" {
			break
		}
		op := p.peek()
		prec := map[string]int{"ИЛИ": 1, "И": 2, "=": 3, "<>": 3, "<": 3, ">": 3, "<=": 3, ">=": 3, "+": 4, "-": 4}[op]
		if prec < min || prec == 0 {
			break
		}
		p.i++
		n = &node{op: op, args: []*node{n, p.expr(prec + 1)}}
	}
	return n
}
func key(n *node) string {
	var b strings.Builder
	var write func(*node)
	write = func(n *node) {
		b.WriteByte('[')
		b.WriteString(strconv.Quote(n.op))
		b.WriteByte(',')
		b.WriteString(strconv.Quote(upper(n.name)))
		b.WriteByte(',')
		v, _ := json.Marshal(n.val)
		b.Write(v)
		b.WriteString(",[")
		for i, a := range n.args {
			if i > 0 {
				b.WriteByte(',')
			}
			write(a)
		}
		b.WriteString("]]")
	}
	write(n)
	return b.String()
}

func boundedTree(n *node, depth int) bool {
	if depth > 64 {
		return false
	}
	for _, a := range n.args {
		if !boundedTree(a, depth+1) {
			return false
		}
	}
	return true
}

func compatible(a, b string) bool {
	return a == b || (a == "reference" || a == "empty_reference") && (b == "reference" || b == "empty_reference")
}
func hasAgg(n *node) bool {
	if n.op == "sum" || n.op == "count" {
		return true
	}
	for _, a := range n.args {
		if hasAgg(a) {
			return true
		}
	}
	return false
}
func (p *parser) check(n *node, inside bool) string {
	for _, a := range n.args {
		p.check(a, inside || n.op == "sum" || n.op == "count")
	}
	bad := func() { p.fail("UNSUPPORTED") }
	switch n.op {
	case "literal":
		if !validValue(n.val) {
			p.fail("SYNTAX")
		}
	case "field":
		name := n.name
		if prefix, rest, ok := strings.Cut(name, "."); ok && p.alias != "" && upper(prefix) == p.alias {
			name = rest
		}
		found := false
		for f, t := range p.fields {
			if upper(f) == upper(name) {
				n.name = f
				n.typ = t
				found = true
				break
			}
		}
		if !found {
			p.fail("UNKNOWN_OR_FORBIDDEN")
		}
		if found {
			exists := false
			for _, f := range p.plan.Fields {
				if f == n.name {
					exists = true
				}
			}
			if !exists {
				p.plan.Fields = append(p.plan.Fields, n.name)
			}
		}
	case "count":
		if inside {
			bad()
		}
		n.typ = "number"
	case "sum":
		if inside || n.args[0].typ != "number" {
			bad()
		}
		n.typ = "number"
	case "neg":
		if n.args[0].typ != "number" {
			bad()
		}
		n.typ = "number"
	case "+", "-":
		if n.args[0].typ != "number" || n.args[1].typ != "number" {
			bad()
		}
		n.typ = "number"
	case "И", "ИЛИ", "НЕ":
		for _, a := range n.args {
			if a.typ != "boolean" {
				bad()
			}
		}
		n.typ = "boolean"
	case "case":
		n.typ = n.args[len(n.args)-1].typ
		for i, a := range n.args[:len(n.args)-1] {
			if i%2 == 1 && n.typ == "empty_reference" && a.typ == "reference" {
				n.typ = "reference"
			}
			if i%2 == 0 && a.typ != "boolean" || i%2 == 1 && !compatible(a.typ, n.typ) {
				bad()
			}
		}
	default:
		if !compatible(n.args[0].typ, n.args[1].typ) {
			for _, arg := range n.args {
				if arg.op == "literal" && arg.name != "" {
					p.fail("PARAMETER")
				}
			}
			bad()
		}
		n.typ = "boolean"
	}
	return n.typ
}
func grouped(n *node, gs map[string]bool) bool {
	if gs[key(n)] {
		return true
	}
	if n.op == "sum" || n.op == "count" || n.op == "literal" {
		return true
	}
	if n.op == "field" {
		return false
	}
	for _, a := range n.args {
		if !grouped(a, gs) {
			return false
		}
	}
	return true
}
func Compile(text string, params []Parameter, tables map[string]Table) (*Plan, *Issue) {
	if len(params) > 64 {
		return nil, &Issue{"LIMIT", "Too many parameters"}
	}
	ts, e := lex(text)
	if e != nil {
		return nil, e
	}
	plan := &Plan{Fields: []string{}, Names: []string{}, Types: []string{}}
	p := &parser{ts: ts, params: map[string]Value{}, used: map[string]bool{}, plan: plan}
	for _, v := range params {
		k := upper(v.Name)
		if _, ok := p.params[k]; ok || !validName(v.Name) || !validValue(v.Value) {
			p.fail("PARAMETER")
		}
		p.params[k] = v.Value
	}
	p.need("ВЫБРАТЬ")
	if !p.take("РАЗРЕШЕННЫЕ") {
		p.fail("READ_POLICY")
	}
	if p.take("ПЕРВЫЕ") {
		t := p.ts[p.i]
		if t.kind != "number" {
			p.fail("SYNTAX")
		} else {
			p.i++
			n, err := strconv.Atoi(t.text)
			if err != nil || n < 1 {
				p.fail("SYNTAX")
			}
			plan.limit = n
		}
	}
	for p.issue == nil {
		n := p.expr(1)
		name := ""
		if p.take("КАК") {
			name = p.ident()
		}
		plan.selectExpr = append(plan.selectExpr, n)
		plan.Names = append(plan.Names, name)
		if len(plan.Names) > 64 {
			p.fail("LIMIT")
		}
		if !p.take(",") {
			break
		}
	}
	p.need("ИЗ")
	src := p.path()
	found := false
	for s, t := range tables {
		if upper(s) == upper(src) {
			plan.Source = s
			p.fields = t.Fields
			found = true
			break
		}
	}
	if !found {
		p.fail("UNKNOWN_OR_FORBIDDEN")
	}
	p.need("КАК")
	p.alias = upper(p.ident())
	if p.take("ГДЕ") {
		plan.where = p.expr(1)
	}
	if p.take("СГРУППИРОВАТЬ") {
		p.need("ПО")
		for p.issue == nil {
			plan.group = append(plan.group, p.expr(1))
			if len(plan.group) > 64 {
				p.fail("LIMIT")
			}
			if !p.take(",") {
				break
			}
		}
	}
	orders := []*node{}
	dirs := []bool{}
	if p.take("УПОРЯДОЧИТЬ") {
		p.need("ПО")
		for p.issue == nil {
			orders = append(orders, p.expr(1))
			if len(orders) > 64 {
				p.fail("LIMIT")
			}
			desc := p.take("УБЫВ")
			if !desc {
				p.take("ВОЗР")
			}
			dirs = append(dirs, desc)
			if !p.take(",") {
				break
			}
		}
	}
	if p.ts[p.i].kind != "eof" {
		p.fail("UNSUPPORTED")
	}
	if p.issue != nil {
		return nil, p.issue
	}
	all := append(append(append([]*node{}, plan.selectExpr...), plan.group...), orders...)
	if plan.where != nil {
		all = append(all, plan.where)
	}
	for _, n := range all {
		if !boundedTree(n, 1) {
			return nil, &Issue{"LIMIT", "Expression is too complex"}
		}
	}
	for i, n := range plan.selectExpr {
		plan.Types = append(plan.Types, p.check(n, false))
		if hasAgg(n) {
			plan.aggregate = true
		}
		if plan.Names[i] == "" {
			if n.op == "field" {
				parts := strings.Split(n.name, ".")
				plan.Names[i] = parts[len(parts)-1]
			} else {
				plan.Names[i] = fmt.Sprintf("Колонка%d", i+1)
			}
		}
		for j := 0; j < i; j++ {
			if upper(plan.Names[j]) == upper(plan.Names[i]) {
				p.fail("SYNTAX")
			}
		}
	}
	if plan.where != nil {
		if p.check(plan.where, false) != "boolean" || hasAgg(plan.where) {
			p.fail("UNSUPPORTED")
		}
	}
	for _, g := range plan.group {
		p.check(g, false)
		if hasAgg(g) {
			p.fail("UNSUPPORTED")
		}
	}
	if plan.aggregate || len(plan.group) > 0 {
		groupKeys := make(map[string]bool, len(plan.group))
		for _, g := range plan.group {
			groupKeys[key(g)] = true
		}
		for _, n := range plan.selectExpr {
			if !grouped(n, groupKeys) {
				p.fail("UNSUPPORTED")
			}
		}
	}
	for i, n := range orders {
		idx := -1
		if n.op == "field" {
			for j, name := range plan.Names {
				if upper(name) == upper(n.name) {
					idx = j
					break
				}
			}
		}
		if idx < 0 {
			p.check(n, false)
			for j, s := range plan.selectExpr {
				if key(n) == key(s) {
					idx = j
					break
				}
			}
		}
		if idx < 0 {
			p.fail("UNSUPPORTED")
		}
		plan.order = append(plan.order, ordering{idx, dirs[i]})
	}
	for name := range p.params {
		if !p.used[name] {
			p.fail("PARAMETER")
		}
	}
	if p.issue != nil {
		return nil, p.issue
	}
	return plan, nil
}

func validName(s string) bool {
	if utf8.RuneCountInString(s) > 128 || s == "" {
		return false
	}
	for i, r := range s {
		if r != '_' && !(r >= 'А' && r <= 'я' || r == 'Ё' || r == 'ё' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') && !(i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func validValue(v Value) bool {
	switch v.Type {
	case "string":
		s, ok := v.Value.(string)
		return ok && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 4096
	case "date":
		s, ok := v.Value.(string)
		if !ok || len(s) != 19 {
			return false
		}
		d, err := time.Parse("2006-01-02T15:04:05", s)
		return err == nil && d.Year() > 0 && d.Format("2006-01-02T15:04:05") == s
	case "number":
		s, ok := v.Value.(string)
		if !ok {
			return false
		}
		_, ok = decimal(s)
		return ok
	case "boolean":
		_, ok := v.Value.(bool)
		return ok
	case "reference":
		return v.Object != "" && v.ID != "" && v.Value == nil
	case "empty_reference":
		return v.Object != "" && v.ID == "" && v.Value == nil
	}
	return false
}
func decimal(s string) (*big.Rat, bool) {
	if len(s) == 0 || len(s) > 40 {
		return nil, false
	}
	i := 0
	if s[0] == '-' {
		i++
	}
	if i == len(s) || s[i] < '0' || s[i] > '9' {
		return nil, false
	}
	if s[i] == '0' && i+1 < len(s) && s[i+1] != '.' {
		return nil, false
	}
	digits := 0
	dot := false
	for ; i < len(s); i++ {
		if s[i] == '.' && !dot {
			dot = true
			continue
		}
		if s[i] < '0' || s[i] > '9' {
			return nil, false
		}
		digits++
	}
	if digits == 0 || s[len(s)-1] == '.' {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	return r, ok
}
func number(v Value) *big.Rat {
	s, ok := v.Value.(string)
	if !ok {
		panic("invalid numeric cell")
	}
	r, ok := decimal(s)
	if !ok {
		panic("invalid numeric cell")
	}
	return r
}
func numeric(r *big.Rat, scales ...int) Value {
	// Addition and subtraction preserve a denominator containing only factors 2 and 5.
	d := new(big.Int).Set(r.Denom())
	two, five := big.NewInt(2), big.NewInt(5)
	a, b := 0, 0
	for new(big.Int).Mod(d, two).Sign() == 0 {
		d.Quo(d, two)
		a++
	}
	for new(big.Int).Mod(d, five).Sign() == 0 {
		d.Quo(d, five)
		b++
	}
	scale := a
	if b > scale {
		scale = b
	}
	for _, s := range scales {
		if s > scale {
			scale = s
		}
	}
	s := r.FloatString(scale)
	if len(s) > 40 {
		panic("decimal overflow")
	}
	return Value{Type: "number", Value: s}
}
func valueScale(v Value) int {
	s := v.Value.(string)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}
func compare(a, b Value) int {
	if !compatible(a.Type, b.Type) {
		panic("inconsistent cell types")
	}
	if a.Type == "number" {
		return number(a).Cmp(number(b))
	}
	if a.Type == "date" {
		av, aerr := time.Parse("2006-01-02T15:04:05", a.Value.(string))
		bv, berr := time.Parse("2006-01-02T15:04:05", b.Value.(string))
		if aerr != nil || berr != nil {
			panic("invalid date cell")
		}
		return av.Compare(bv)
	}
	if a.Type == "boolean" {
		av, aok := a.Value.(bool)
		bv, bok := b.Value.(bool)
		if !aok || !bok {
			panic("invalid boolean cell")
		}
		if av == bv {
			return 0
		}
		if av {
			return 1
		}
		return -1
	}
	if a.Type == "reference" || a.Type == "empty_reference" {
		if c := strings.Compare(a.Object, b.Object); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}
	av, aok := a.Value.(string)
	bv, bok := b.Value.(string)
	if !aok || !bok {
		panic("invalid cell")
	}
	return strings.Compare(av, bv)
}
func truth(v Value) bool {
	b, ok := v.Value.(bool)
	if v.Type != "boolean" || !ok {
		panic("invalid boolean cell")
	}
	return b
}
func eval(ctx context.Context, n *node, row map[string]Value, group []map[string]Value) Value {
	if ctx.Err() != nil {
		panic("execution canceled")
	}
	switch n.op {
	case "literal":
		return n.val
	case "field":
		v, ok := row[n.name]
		if !ok || !compatible(v.Type, n.typ) || !validValue(v) {
			panic("missing or inconsistent cell")
		}
		return v
	case "count":
		return Value{Type: "number", Value: strconv.Itoa(len(group))}
	case "sum":
		sum := new(big.Rat)
		scale := 0
		for _, r := range group {
			v := eval(ctx, n.args[0], r, nil)
			if s := valueScale(v); s > scale {
				scale = s
			}
			sum.Add(sum, number(v))
			numeric(sum, scale) // Enforce precision limits on intermediate results too.
		}
		return numeric(sum, scale)
	case "case":
		for i := 0; i < len(n.args)-1; i += 2 {
			if truth(eval(ctx, n.args[i], row, group)) {
				return eval(ctx, n.args[i+1], row, group)
			}
		}
		return eval(ctx, n.args[len(n.args)-1], row, group)
	case "neg":
		v := eval(ctx, n.args[0], row, group)
		return numeric(new(big.Rat).Neg(number(v)), valueScale(v))
	case "НЕ":
		return Value{Type: "boolean", Value: !truth(eval(ctx, n.args[0], row, group))}
	}
	a := eval(ctx, n.args[0], row, group)
	if n.op == "И" && !truth(a) {
		return Value{Type: "boolean", Value: false}
	}
	if n.op == "ИЛИ" && truth(a) {
		return Value{Type: "boolean", Value: true}
	}
	b := eval(ctx, n.args[1], row, group)
	switch n.op {
	case "+":
		return numeric(new(big.Rat).Add(number(a), number(b)), valueScale(a), valueScale(b))
	case "-":
		return numeric(new(big.Rat).Sub(number(a), number(b)), valueScale(a), valueScale(b))
	case "И", "ИЛИ":
		return Value{Type: "boolean", Value: truth(b)}
	}
	c := compare(a, b)
	v := false
	switch n.op {
	case "=":
		v = c == 0
	case "<>":
		v = c != 0
	case "<":
		v = c < 0
	case ">":
		v = c > 0
	case "<=":
		v = c <= 0
	case ">=":
		v = c >= 0
	}
	return Value{Type: "boolean", Value: v}
}

// Execute evaluates only caller-supplied authorized rows. Compilation never reads Table.Rows.
func (p *Plan) Execute(ctx context.Context, rows []map[string]Value) (result [][]Value, issue *Issue) {
	if ctx.Err() != nil {
		return nil, &Issue{"LIMIT", "Query execution canceled"}
	}
	defer func() {
		if recover() != nil {
			result = nil
			issue = &Issue{"UNSUPPORTED", "Query evaluation failed or was canceled"}
		}
	}()
	result = [][]Value{}
	groups := [][]map[string]Value{}
	indices := map[string]int{}
	groupedQuery := p.aggregate || len(p.group) > 0
	if p.aggregate && len(p.group) == 0 {
		groups = append(groups, []map[string]Value{})
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return nil, &Issue{"LIMIT", "Query execution canceled"}
		}
		if p.where != nil && !truth(eval(ctx, p.where, row, nil)) {
			continue
		}
		if !groupedQuery {
			groups = append(groups, []map[string]Value{row})
			continue
		}
		if len(p.group) == 0 {
			groups[0] = append(groups[0], row)
			continue
		}
		vals := []Value{}
		for _, g := range p.group {
			v := eval(ctx, g, row, nil)
			if v.Type == "number" {
				v = numeric(number(v))
			}
			vals = append(vals, v)
		}
		data, _ := json.Marshal(vals)
		k := string(data)
		idx, ok := indices[k]
		if !ok {
			idx = len(groups)
			indices[k] = idx
			groups = append(groups, []map[string]Value{})
		}
		groups[idx] = append(groups[idx], row)
	}
	for _, group := range groups {
		var row map[string]Value
		if len(group) > 0 {
			row = group[0]
		}
		out := make([]Value, len(p.selectExpr))
		for i, n := range p.selectExpr {
			out[i] = eval(ctx, n, row, group)
		}
		result = append(result, out)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if ctx.Err() != nil {
			panic("execution canceled")
		}
		for _, o := range p.order {
			c := compare(result[i][o.index], result[j][o.index])
			if c != 0 {
				if o.desc {
					return c > 0
				}
				return c < 0
			}
		}
		return false
	})
	if p.limit > 0 && len(result) > p.limit {
		result = result[:p.limit]
	}
	return result, nil
}
