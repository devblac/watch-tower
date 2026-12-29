package sink

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"text/template"
)

const defaultTemplate = "ALERT {{.RuleID}} {{.Chain}} {{.TxHash}}"

// messageTemplate renders alert messages. Besides standard text/template syntax
// ({{.TxHash}}) it supports bare variables: {{txhash}}, {{rule_id}}, and any
// decoded event argument such as {{value}} or {{from}}.
type messageTemplate struct {
	tmpl *template.Template
	// argNames are the identifiers in the template that are neither built-in
	// functions nor event variables. They are looked up in the event's args.
	argNames []string
}

var identifierRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// templateBuiltins are text/template's own functions, which must stay callable.
var templateBuiltins = map[string]bool{
	"and": true, "call": true, "html": true, "index": true, "slice": true,
	"js": true, "len": true, "not": true, "or": true, "print": true,
	"printf": true, "println": true, "urlquery": true, "eq": true, "ge": true,
	"gt": true, "le": true, "lt": true, "ne": true,
}

func parseTemplate(text string) (*messageTemplate, error) {
	if text == "" {
		text = defaultTemplate
	}

	// text/template resolves function names at parse time, before any event
	// exists, so every other identifier is registered as an argument lookup.
	// Registering a word that turns out to be plain text is harmless.
	vars := eventFuncs(EventPayload{}, nil)
	var argNames []string
	for _, name := range identifierRe.FindAllString(text, -1) {
		if _, known := vars[name]; !known && !templateBuiltins[name] {
			argNames = append(argNames, name)
		}
	}

	t, err := template.New("msg").Funcs(eventFuncs(EventPayload{}, argNames)).Parse(text)
	if err != nil {
		return nil, err
	}
	return &messageTemplate{tmpl: t, argNames: argNames}, nil
}

func (m *messageTemplate) execute(p EventPayload) (string, error) {
	// Clone so that concurrent sends do not share per-event functions.
	t, err := m.tmpl.Clone()
	if err != nil {
		return "", fmt.Errorf("clone template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Funcs(eventFuncs(p, m.argNames)).Execute(&buf, p); err != nil {
		return "", fmt.Errorf("render template: %w", err)
	}
	return buf.String(), nil
}

// eventFuncs returns the helpers and variables available for one event.
// An argument the event does not have renders as "<no value>", so a typo in a
// template never suppresses the alert itself.
func eventFuncs(p EventPayload, argNames []string) template.FuncMap {
	funcs := template.FuncMap{
		"rule_id":   func() string { return p.RuleID },
		"chain":     func() string { return p.Chain },
		"source_id": func() string { return p.SourceID },
		"height":    func() uint64 { return p.Height },
		"hash":      func() string { return p.Hash },
		"txhash":    func() string { return p.TxHash },
		"app_id":    func() uint64 { return p.AppID },
		// pretty_json formats its argument, or the whole event without one.
		"pretty_json": func(v ...any) (string, error) {
			var target any = p
			if len(v) > 0 {
				target = v[0]
			}
			out, err := json.MarshalIndent(target, "", "  ")
			return string(out), err
		},
		"toJson": func(v any) (string, error) {
			out, err := json.Marshal(v)
			return string(out), err
		},
		"short_addr": func(v any) string {
			addr := fmt.Sprint(v)
			if len(addr) <= 10 {
				return addr
			}
			return addr[:6] + "..." + addr[len(addr)-4:]
		},
	}
	for _, name := range argNames {
		funcs[name] = func() any {
			if v, ok := p.Args[name]; ok {
				return v
			}
			return "<no value>"
		}
	}
	return funcs
}
