// Package memory keeps the curated memory: one state blob per scope, changed
// only by patches whose quotes are checked against the event log.
package memory

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

const stateVersion = 2

type Tombstone struct {
	ID        string `json:"id"`
	Reason    string `json:"reason"`
	RetiredAt string `json:"retired_at"`
}

// StoredUnit adds the position a unit has in time: UnitTime is its latest
// evidence, and Seq breaks ties between equal times by Hub append order.
type StoredUnit struct {
	Unit         domain.MemoryUnit `json:"unit"`
	UnitTime     string            `json:"unit_time"`
	Seq          int64             `json:"seq"`
	CreatedAt    string            `json:"created_at"`
	SupersededBy *string           `json:"superseded_by"`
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
		entry := c.Object(item, at)
		unit := StoredUnit{
			Unit:      c.MemoryUnit(domain.Field(entry, "unit"), at+".unit"),
			UnitTime:  c.Time(domain.Field(entry, "unit_time"), at+".unit_time"),
			Seq:       c.Count(domain.Field(entry, "seq"), at+".seq"),
			CreatedAt: c.Time(domain.Field(entry, "created_at"), at+".created_at"),
		}
		if superseded := domain.Field(entry, "superseded_by"); superseded != nil {
			by := c.Verbatim(superseded, at+".superseded_by")
			unit.SupersededBy = &by
		}
		if unit.Unit.Scope != scope {
			c.Fail(at+".unit.scope", fmt.Sprintf("unit %s belongs to %s", unit.Unit.ID, unit.Unit.Scope))
		}
		state.Units = append(state.Units, unit)
	}
	for index, item := range c.Array(domain.Field(record, "tombstones"), "state.tombstones") {
		at := fmt.Sprintf("state.tombstones[%d]", index)
		entry := c.Object(item, at)
		state.Tombstones = append(state.Tombstones, Tombstone{
			ID:        c.String(domain.Field(entry, "id"), at+".id"),
			Reason:    c.Prose(domain.Field(entry, "reason"), at+".reason"),
			RetiredAt: c.Time(domain.Field(entry, "retired_at"), at+".retired_at"),
		})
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

// newestFirst orders units by their latest evidence.
func newestFirst(a, b StoredUnit) int {
	if order := timeOf(b.UnitTime).Compare(timeOf(a.UnitTime)); order != 0 {
		return order
	}
	if a.Seq != b.Seq {
		return int(b.Seq - a.Seq)
	}
	return strings.Compare(a.Unit.ID, b.Unit.ID)
}
