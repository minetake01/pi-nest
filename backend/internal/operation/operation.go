// Package operation lists what a GUI can tell a node to do. The screens, the
// signed instruction and the node use the same name.
package operation

import "time"

// Operation is one entry of the list.
type Operation struct {
	// Timeout is how long the answer may take: zero is the usual limit, and a
	// negative one is none.
	Timeout time.Duration
	// Session says that the parameters name a session, whose node carries it out.
	// The others name the node itself.
	Session bool
	// Open leaves the parameters unsealed: with pictures they would get too large
	// for one message.
	Open bool
}

// NoTimeout is for a turn, which takes as long as it takes.
const NoTimeout time.Duration = -1

const (
	start = time.Minute
	// A local model may have to load first, and work without a GPU.
	transcribe = 5 * time.Minute
)

var All = map[string]Operation{
	"nodes.models":                    {},
	"nodes.set_defaults":              {},
	"nodes.settings":                  {},
	"nodes.update_settings":           {},
	"nodes.set_provider":              {},
	"nodes.remove_provider":           {},
	"nodes.set_manual_model":          {},
	"nodes.remove_manual_model":       {},
	"nodes.commands":                  {},
	"nodes.list_folders":              {},
	"nodes.set_project_folder":        {},
	"nodes.voice":                     {},
	"nodes.voice_save":                {},
	"nodes.voice_install":             {},
	"nodes.voice_cancel":              {},
	"nodes.voice_check_update":        {},
	"nodes.voice_remove":              {},
	"nodes.voice_prepare":             {},
	"nodes.voice_terms":               {},
	"nodes.voice_transcribe":          {Timeout: transcribe},
	"nodes.sidecar_status":            {},
	"nodes.sidecar_check_update":      {},
	"nodes.sidecar_install":           {},
	"nodes.sidecar_cancel":            {},
	"nodes.sidecar_start":             {Timeout: start},
	"nodes.sidecar_credentials":       {},
	"nodes.sidecar_quotas":            {},
	"nodes.sidecar_delete_credential": {},
	"nodes.sidecar_oauth_start":       {},
	"nodes.sidecar_oauth_status":      {},
	"nodes.sidecar_oauth_callback":    {},
	"nodes.sidecar_oauth_cancel":      {},
	"sessions.create":                 {Timeout: start},
	"sessions.prompt":                 {Timeout: NoTimeout, Session: true, Open: true},
	"sessions.steer":                  {Session: true},
	"sessions.cancel":                 {Session: true},
	"sessions.set_config":             {Session: true},
	"sessions.move":                   {Timeout: start, Session: true},
	"sessions.get_config":             {Session: true},
	"sessions.context":                {Session: true},
	"sessions.context_usage":          {Session: true},
	"sessions.record_speech":          {Session: true},
	"permissions.respond":             {Session: true},
	"jobs.stop":                       {Session: true},
}

// Longest is the limit for the longest operation that has one.
const Longest = transcribe
