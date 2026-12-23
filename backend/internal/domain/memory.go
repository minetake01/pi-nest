package domain

import (
	"fmt"
	"strings"
)

const (
	GlobalScope        = "global"
	projectScopePrefix = "project:"
)

func ProjectScope(projectID string) string { return projectScopePrefix + projectID }

// ProjectOfScope returns "" for the global scope.
func ProjectOfScope(scope string) string {
	return strings.TrimPrefix(strings.TrimPrefix(scope, GlobalScope), projectScopePrefix)
}

func ScopesForProject(projectID string) []string {
	if projectID == "" {
		return []string{GlobalScope}
	}
	return []string{GlobalScope, ProjectScope(projectID)}
}

type Evidence struct {
	EventID  string `json:"event_id"`
	StatedAt string `json:"stated_at"`
	Quote    string `json:"quote"`
}

type MemoryUnit struct {
	ID         string     `json:"id"`
	Scope      string     `json:"scope"`
	Content    string     `json:"content"`
	Sources    []Evidence `json:"sources"`
	Supersedes []string   `json:"supersedes"`
}

// PatchOp is either a put, which carries Unit, or a retire.
type PatchOp struct {
	Op     string      `json:"op"`
	Unit   *MemoryUnit `json:"unit,omitempty"`
	ID     string      `json:"id,omitempty"`
	Reason string      `json:"reason,omitempty"`
}

// Patch is the unit of idempotency: replaying a PatchID with the same
// operations changes nothing, and reusing it with others is an error.
type Patch struct {
	PatchID string
	RunID   string
	Ops     []PatchOp
}

func (c *Check) Scope(value any, path string) string {
	scope := c.String(value, path)
	if scope != GlobalScope && (!strings.HasPrefix(scope, projectScopePrefix) || len(scope) == len(projectScopePrefix)) {
		c.Fail(path, `expected "global" or "project:<project_id>"`)
	}
	return scope
}

func (c *Check) MemoryUnit(value any, path string) MemoryUnit {
	record := c.Object(value, path)
	sources := c.Array(Field(record, "sources"), path+".sources")
	unit := MemoryUnit{
		ID:      c.String(Field(record, "id"), path+".id"),
		Scope:   c.Scope(Field(record, "scope"), path+".scope"),
		Content: c.Prose(Field(record, "content"), path+".content"),
		Sources: make([]Evidence, 0, len(sources)),
	}
	for index, item := range sources {
		at := fmt.Sprintf("%s.sources[%d]", path, index)
		source := c.Object(item, at)
		unit.Sources = append(unit.Sources, Evidence{
			StatedAt: c.Time(Field(source, "stated_at"), at+".stated_at"),
			EventID:  c.String(Field(source, "event_id"), at+".event_id"),
			Quote:    c.Prose(Field(source, "quote"), at+".quote"),
		})
	}
	unit.Supersedes = c.Strings(Field(record, "supersedes"), path+".supersedes")
	return unit
}

func ParsePatch(args Object, path string) (Patch, error) {
	c := &Check{}
	patch := Patch{PatchID: c.String(Field(args, "patch_id"), path+".patch_id")}
	for index, item := range c.Array(Field(args, "ops"), path+".ops") {
		at := fmt.Sprintf("%s.ops[%d]", path, index)
		record := c.Object(item, at)
		op := PatchOp{Op: c.String(Field(record, "op"), at+".op")}
		switch op.Op {
		case "put":
			unit := c.MemoryUnit(Field(record, "unit"), at+".unit")
			op.Unit = &unit
		case "retire":
			op.ID = c.String(Field(record, "id"), at+".id")
			op.Reason = c.Prose(Field(record, "reason"), at+".reason")
		default:
			c.Fail(at+".op", `expected "put" or "retire"`)
		}
		patch.Ops = append(patch.Ops, op)
	}
	return patch, c.Err
}

// MemoryRun records which input one Memory Runner execution covered and how it
// ended. What it changed stays in the memory history, which points back here.
type MemoryRun struct {
	Seq           int64          `json:"seq,omitempty"`
	RunID         string         `json:"run_id"`
	Status        string         `json:"status"`
	FromSeq       int64          `json:"from_seq"`
	ToSeq         int64          `json:"to_seq"`
	FromEventID   string         `json:"from_event_id"`
	FromSessionID string         `json:"from_session_id"`
	ToEventID     string         `json:"to_event_id"`
	EventCount    int            `json:"event_count"`
	SessionCount  int            `json:"session_count"`
	StartedAt     string         `json:"started_at"`
	FinishedAt    string         `json:"finished_at"`
	Turn          *MemoryRunTurn `json:"turn,omitempty"`
	Error         string         `json:"error,omitempty"`
}

type MemoryRunTurn struct {
	Model       string         `json:"model"`
	TotalTokens int            `json:"total_tokens"`
	Tools       map[string]int `json:"tools"`
}
