package onedebug

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// Locals enumerates the selected stack frame's immediate context using the
// native evalLocalVariables command, with NO calcItem/expression/property path.
// It never expands objects or calls evalExpr. Presentations are limited to 4 KiB.
// Native debugger presentations are still produced by the platform; callers
// must treat their content as sensitive application data.
func (c *Client) Locals(ctx context.Context, frameIndex int) ([]Variable, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(true); e != nil {
		return nil, e
	}
	if !c.stopped || frameIndex < 0 || frameIndex >= len(c.frames) {
		return nil, ErrNotStopped
	}
	id := newID()
	ready := make(chan node, 1)
	c.results[id] = ready
	defer delete(c.results, id)
	expr := el(reqNS, "expr", "", el(calcNS, "stackLevel", strconv.Itoa(frameIndex)),
		el(calcNS, "srcCalcInfo", "", el(calcNS, "expressionResultID", id), el(calcNS, "interfaces", "context"), el(calcNS, "startIndex", "0"), el(calcNS, "pageSize", "256")),
		el(calcNS, "presOptions", "", el(calcNS, "maxTextSize", "4096"), el(calcNS, "stopOnFirstEOL", "true")))
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, e := c.call(ctx, "evalLocalVariables", el(reqNS, "calcWaitingTime", "100"), targetNode("targetID", c.selection.TargetID), expr)
	if e != nil {
		c.rescueLocked()
		return nil, e
	}
	result := r.child("result")
	if result.XMLName.Local != "" {
		if result.value("expressionResultID") != id {
			return nil, errors.New("uncorrelated locals result")
		}
		return parseLocals(result)
	}
	// The single long-poll reader delivers asynchronous results. Release
	// the lock while waiting and validate the stop again before returning.
	c.mu.Unlock()
	select {
	case result = <-ready:
	case <-c.done:
	case <-ctx.Done():
	}
	c.mu.Lock()
	if c.closed {
		return nil, ErrClosed
	}
	if ctx.Err() != nil {
		c.rescueLocked()
		return nil, ctx.Err()
	}
	if !c.stopped || c.results[id] != ready {
		return nil, ErrNotStopped
	}
	return parseLocals(result)
}
func parseLocals(result node) ([]Variable, error) {
	if result.value("errorOccurred") == "true" {
		return nil, errors.New("platform could not enumerate local variables")
	}
	state := result.value("evalResultState")
	if state != "correctly" {
		return nil, errors.New("locals result is not complete")
	}
	calc := result.child("calculationResult")
	if calc.value("viewInterface") != "context" && calc.value("viewInterface") != "Context" {
		return nil, errors.New("unexpected locals result interface")
	}
	items := calc.all("valueOfContextPropInfo")
	if len(items) > 256 {
		return nil, errors.New("locals exceed variable limit")
	}
	vars := make([]Variable, 0, len(items))
	for _, item := range items {
		p, v := item.child("propInfo"), item.child("valueInfo")
		name := p.value("propName")
		if len(name) > 1024 {
			return nil, errors.New("locals name exceeds limit")
		}
		readable := p.value("isReaded") == "true"
		value := ""
		if readable {
			value = decoded(v.value("pres"))
		}
		vars = append(vars, Variable{Name: name, Type: v.value("typeName"), Value: value, Readable: readable})
	}
	return vars, nil
}
