// Package memory keeps what the user told: one state blob per scope. A memory is
// written from messages whose quotes are checked against the event log, and the
// user can edit, delete and erase it.
package memory

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

const stateVersion = 2

// Tombstone is a deleted memory. Unit is nil for one deleted before deleted
// memories were kept.
type Tombstone struct {
	ID        string      `json:"id"`
	Reason    string      `json:"reason"`
	RetiredAt string      `json:"retired_at"`
	Unit      *StoredUnit `json:"unit,omitempty"`
}

// StoredUnit adds the position a unit has in time: UnitTime is when the user
// last said it, and Seq breaks ties between equal times by Hub append order.
// EditedAt is empty unless the user rewrote the text.
type StoredUnit struct {
	Unit         domain.MemoryUnit `json:"unit"`
	UnitTime     string            `json:"unit_time"`
	Seq          int64             `json:"seq"`
	CreatedAt    string            `json:"created_at"`
	EditedAt     string            `json:"edited_at,omitempty"`
	SupersededBy *string           `json:"superseded_by"`
}

// Stated is when the text in its present form came from the user.
func (u StoredUnit) Stated() string {
	if u.EditedAt != "" {
		return u.EditedAt
	}
	return u.UnitTime
}

type AppliedPatch struct {
	PatchID   string `json:"patch_id"`
	AppliedAt string `json:"applied_at"`
	RunID     string `json:"run_id,omitempty"`
	Ops       []any  `json:"ops"`
}

type State struct {
	Version    int            `json:"version"`
	Scope      string         `json:"scope"`
	Revision   int64          `json:"revision"`
	UpdatedAt  string         `json:"updated_at"`
	Units      []StoredUnit   `json:"units"`
	Tombstones []Tombstone    `json:"tombstones"`
	History    []AppliedPatch `json:"history"`
}

func stateKey(scope string) string {
	place := domain.GlobalScope
	if project := domain.ProjectOfScope(scope); project != "" {
		place = "projects/" + strings.ReplaceAll(url.QueryEscape(project), "+", "%20")
	}
	return "memory/v1/scopes/" + place + "/state.json"
}

func parseState(data []byte, scope string) (*State, error) {
	value, err := domain.Decode(data)
	if err != nil {
		return nil, err
	}
	c := &domain.Check{}
	record := c.Object(value, "state")
	if version, ok := record["version"].(json.Number); !ok || version.String() != fmt.Sprint(stateVersion) {
		c.Fail("state.version", fmt.Sprintf("unsupported version %v", record["version"]))
	}
	if record["scope"] != scope {
		c.Fail("state.scope", fmt.Sprintf("state was written for %v", record["scope"]))
	}
	state := &State{
		Version: stateVersion, Scope: scope,
		Revision:  c.Count(domain.Field(record, "revision"), "state.revision"),
		UpdatedAt: c.Time(domain.Field(record, "updated_at"), "state.updated_at"),
		Units:     []StoredUnit{}, Tombstones: []Tombstone{}, History: []AppliedPatch{},
	}
	for index, item := range c.Array(domain.Field(record, "units"), "state.units") {
		at := fmt.Sprintf("state.units[%d]", index)
		state.Units = append(state.Units, parseUnit(c, item, at, scope))
	}
	for index, item := range c.Array(domain.Field(record, "tombstones"), "state.tombstones") {
		at := fmt.Sprintf("state.tombstones[%d]", index)
		entry := c.Object(item, at)
		tombstone := Tombstone{
			ID:        c.String(domain.Field(entry, "id"), at+".id"),
			Reason:    c.Prose(domain.Field(entry, "reason"), at+".reason"),
			RetiredAt: c.Time(domain.Field(entry, "retired_at"), at+".retired_at"),
		}
		if kept := domain.Field(entry, "unit"); !domain.IsMissing(kept) {
			unit := parseUnit(c, kept, at+".unit", scope)
			tombstone.Unit = &unit
		}
		state.Tombstones = append(state.Tombstones, tombstone)
	}
	for index, item := range c.Array(domain.Field(record, "history"), "state.history") {
		at := fmt.Sprintf("state.history[%d]", index)
		entry := c.Object(item, at)
		patch := AppliedPatch{
			PatchID:   c.String(domain.Field(entry, "patch_id"), at+".patch_id"),
			AppliedAt: c.Time(domain.Field(entry, "applied_at"), at+".applied_at"),
			Ops:       c.Array(domain.Field(entry, "ops"), at+".ops"),
		}
		if run := c.Optional(domain.Field(entry, "run_id"), at+".run_id"); run != nil {
			patch.RunID = *run
		}
		state.History = append(state.History, patch)
	}
	return state, c.Err
}

func parseUnit(c *domain.Check, value any, at, scope string) StoredUnit {
	entry := c.Object(value, at)
	unit := StoredUnit{
		Unit:      c.MemoryUnit(domain.Field(entry, "unit"), at+".unit"),
		UnitTime:  c.Time(domain.Field(entry, "unit_time"), at+".unit_time"),
		Seq:       c.Count(domain.Field(entry, "seq"), at+".seq"),
		CreatedAt: c.Time(domain.Field(entry, "created_at"), at+".created_at"),
	}
	if edited := domain.Field(entry, "edited_at"); !domain.IsMissing(edited) {
		unit.EditedAt = c.Time(edited, at+".edited_at")
	}
	if superseded := domain.Field(entry, "superseded_by"); superseded != nil {
		by := c.Verbatim(superseded, at+".superseded_by")
		unit.SupersededBy = &by
	}
	if unit.Unit.Scope != scope {
		c.Fail(at+".unit.scope", fmt.Sprintf("unit %s belongs to %s", unit.Unit.ID, unit.Unit.Scope))
	}
	return unit
}

func (s *State) find(id string) *StoredUnit {
	for index := range s.Units {
		if s.Units[index].Unit.ID == id {
			return &s.Units[index]
		}
	}
	return nil
}

func (s *State) retired(id string) bool {
	return slices.ContainsFunc(s.Tombstones, func(tombstone Tombstone) bool { return tombstone.ID == id })
}

func (s *State) active() []StoredUnit {
	units := []StoredUnit{}
	for _, unit := range s.Units {
		if unit.SupersededBy == nil {
			units = append(units, unit)
		}
	}
	return units
}

func timeOf(value string) time.Time {
	parsed, _ := domain.ParseTime(value)
	return parsed
}

func newestFirst(a, b StoredUnit) int {
	if order := timeOf(b.Stated()).Compare(timeOf(a.Stated())); order != 0 {
		return order
	}
	if a.Seq != b.Seq {
		return int(b.Seq - a.Seq)
	}
	return strings.Compare(a.Unit.ID, b.Unit.ID)
}
