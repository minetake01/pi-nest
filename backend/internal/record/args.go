package record

import (
	"encoding/json"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// Args are the arguments of a tool that reads. Err keeps the first thing wrong
// with them.
type Args struct {
	domain.Object
	// Project is the one the arguments name, or else the caller's own.
	Project *string
	Err     error
}

func NewArgs(object domain.Object, project *string) *Args {
	args := &Args{Object: object, Project: project}
	if named := args.Optional("project_id"); named != nil {
		args.Project = named
	}
	return args
}

func BadArgument(message string) error {
	return domain.HTTPError(400, "invalid_request", message)
}

func (a *Args) Required(name string) string {
	value, _ := a.Object[name].(string)
	if value == "" && a.Err == nil {
		a.Err = BadArgument(name + " is required")
	}
	return value
}

func (a *Args) Optional(name string) *string {
	if value, ok := a.Object[name].(string); ok && value != "" {
		return &value
	}
	return nil
}

func (a *Args) Integer(name string, fallback, minimum, maximum int) int {
	value, ok := a.Object[name]
	if !ok {
		return fallback
	}
	number, ok := value.(json.Number)
	if ok {
		if result, err := number.Int64(); err == nil && result >= int64(minimum) && result <= int64(maximum) {
			return int(result)
		}
	}
	if a.Err == nil {
		a.Err = BadArgument(fmt.Sprintf("%s must be an integer between %d and %d", name, minimum, maximum))
	}
	return fallback
}
