package record

import (
	"encoding/json"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/protocol"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

// Handle answers what a GUI asks of the record. ok is false for a method that is
// something else.
func (r *Record) Handle(c *serve.Client, message *protocol.Message) (result any, ok bool, err error) {
	var handle func(*serve.Client, *protocol.Message, domain.Object, string) (any, error)
	switch message.Method {
	case "sessions.list":
		result, err = r.list(message)
		return result, true, err
	case "sessions.subscribe":
		handle = r.subscribe
	case "sessions.unsubscribe":
		handle = r.unsubscribe
	case "sessions.set_title":
		handle = r.setTitle
	case "sessions.set_archived":
		handle = r.setArchived
	default:
		return nil, false, nil
	}
	params, err := serve.Params(message)
	if err != nil {
		return nil, true, err
	}
	check := &domain.Check{}
	id := check.String(domain.Field(params, "session_id"), "params.session_id")
	if check.Err != nil {
		return nil, true, check.Err
	}
	result, err = handle(c, message, params, id)
	return result, true, err
}

func (r *Record) list(message *protocol.Message) (any, error) {
	params, err := serve.Params(message)
	if err != nil {
		return nil, err
	}
	check, query := &domain.Check{}, sessionQuery{}
	if value := domain.Field(params, "project_id"); !domain.IsMissing(value) {
		query.project, query.hasProject = check.Nullable(value, "params.project_id"), true
	}
	if value := domain.Field(params, "status"); !domain.IsMissing(value) {
		query.status = check.Enum(value, "params.status", domain.SessionStatuses)
	}
	if value := domain.Field(params, "limit"); !domain.IsMissing(value) {
		query.limit = int(check.Integer(value, "params.limit", 1, maxSessionLimit))
	}
	if check.Err != nil {
		return nil, check.Err
	}
	sessions, err := r.sessions(r.life, query)
	return map[string]any{"sessions": sessions}, err
}

var done = map[string]any{"ok": true}

func (r *Record) setTitle(_ *serve.Client, _ *protocol.Message, params domain.Object, id string) (any, error) {
	check := &domain.Check{}
	title := check.Prose(domain.Field(params, "title"), "params.title")
	if check.Err != nil {
		return nil, check.Err
	}
	return r.edit(id, func() error { return r.DB.SetSessionTitle(r.life, id, title) })
}

func (r *Record) setArchived(_ *serve.Client, _ *protocol.Message, params domain.Object, id string) (any, error) {
	check := &domain.Check{}
	archived := check.Bool(domain.Field(params, "archived"), "params.archived")
	if check.Err != nil {
		return nil, check.Err
	}
	return r.edit(id, func() error { return r.DB.SetSessionArchived(r.life, id, archived) })
}

func (r *Record) edit(id string, change func() error) (any, error) {
	if err := r.ensure(r.life, id); err != nil {
		return nil, err
	}
	if _, err := r.Owner(r.life, id); err != nil {
		return nil, err
	}
	if err := change(); err != nil {
		return nil, err
	}
	if r.Edited != nil {
		r.Edited(id)
	}
	r.SessionsChanged()
	return done, nil
}

func (r *Record) unsubscribe(c *serve.Client, _ *protocol.Message, _ domain.Object, id string) (any, error) {
	r.mu.Lock()
	unsubscribe := r.subscribed[c][id]
	delete(r.subscribed[c], id)
	r.mu.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	return done, nil
}

// subscribe answers by itself, before the first event.
func (r *Record) subscribe(c *serve.Client, message *protocol.Message, params domain.Object, id string) (any, error) {
	check := &domain.Check{}
	after := check.Optional(domain.Field(params, "after_event_id"), "params.after_event_id")
	if check.Err != nil {
		return nil, check.Err
	}
	if err := r.ensure(r.life, id); err != nil {
		return nil, err
	}
	r.mu.Lock()
	taken := r.subscribed[c][id] != nil
	if !taken {
		if r.subscribed[c] == nil {
			r.subscribed[c] = map[string]func(){}
		}
		r.subscribed[c][id] = func() {}
	}
	r.mu.Unlock()
	if taken {
		return nil, domain.AlreadySubscribed(id)
	}
	unsubscribe, err := r.stream.subscribe(r.life, id, after,
		func() {
			r.Sockets.Answer(c, message.ID, map[string]any{"session_id": id, "after_event_id": after})
		},
		func(event domain.Event) { r.Sockets.Tell(c, "session.event", map[string]any{"event": event}) })
	r.mu.Lock()
	switch {
	case err != nil:
		delete(r.subscribed[c], id)
	case r.subscribed[c][id] == nil:
		// It left while the replay was being read.
		defer unsubscribe()
	default:
		r.subscribed[c][id] = unsubscribe
	}
	r.mu.Unlock()
	if err == nil && r.Joined != nil {
		r.Joined(id, func(method string, params any) { r.Sockets.Tell(c, method, params) })
	}
	if c.Closed() {
		r.Gone(c)
	}
	return nil, err
}

// Gone ends what a client subscribed to.
func (r *Record) Gone(c *serve.Client) {
	r.mu.Lock()
	subscribed := r.subscribed[c]
	delete(r.subscribed, c)
	r.mu.Unlock()
	for _, unsubscribe := range subscribed {
		unsubscribe()
	}
}

// Tell passes something on to those who subscribed to a session.
func (r *Record) Tell(sessionID, method string, params any) {
	raw, err := json.Marshal(params)
	if err != nil {
		r.Log("encode %s: %v", method, err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for c, sessions := range r.subscribed {
		if sessions[sessionID] != nil {
			r.Sockets.Tell(c, method, json.RawMessage(raw))
		}
	}
}
