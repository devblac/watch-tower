package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devblac/watch-tower/internal/config"
	"github.com/devblac/watch-tower/internal/sink"
	"github.com/devblac/watch-tower/internal/storage"
)

type failingSink struct{}

func (failingSink) Send(context.Context, sink.EventPayload) error { return errors.New("boom") }

func TestRunnerRecordsAlertsAndSends(t *testing.T) {
	store := newTestStore(t)
	rule := config.Rule{
		ID:    "r1",
		Match: config.MatchSpec{Where: []string{"value > 10"}},
		Sinks: []string{"ok", "bad"},
	}
	cfg := &config.Config{Rules: []config.Rule{rule}}
	okSink := &fakeSink{}
	runner, err := NewRunner(store, cfg, nil, nil, map[string]sink.Sender{"ok": okSink, "bad": failingSink{}}, false, 0, 0)
	if err != nil {
		t.Fatalf("runner: %v", err)
	}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	runner.nowFunc = func() time.Time { return now }

	idx := uint(3)
	evs := []Event{{
		RuleID: "r1", Chain: "evm", SourceID: "main", Height: 99, TxHash: "0xabc", LogIndex: &idx,
		Args: map[string]any{"value": 20, "bytes": []any{func() {}}}, // unencodable arg
	}}
	if err := runner.handleEvents(context.Background(), evs); err == nil {
		t.Fatalf("expected the failing sink error to surface")
	}

	alerts, err := store.ListAlerts(context.Background(), storage.AlertFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(alerts) != 1 {
		t.Fatalf("expected 1 alert, got %d", len(alerts))
	}
	a := alerts[0]
	if a.RuleID != "r1" || a.TxHash != "0xabc" || a.Fingerprint != "r1|main|0xabc|3|0" || !a.CreatedAt.Equal(now) {
		t.Fatalf("unexpected alert: %+v", a.Alert)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(a.PayloadJSON), &doc); err != nil {
		t.Fatalf("payload not JSON: %v", err)
	}
	if doc["height"] != float64(99) || doc["args_error"] == nil {
		t.Fatalf("unexpected payload: %v", doc)
	}
	// Sinks run in rule order: "ok" succeeds, then "bad" fails and stops the pass.
	if len(a.Sends) != 2 {
		t.Fatalf("expected 2 sends, got %+v", a.Sends)
	}
	statuses := map[string]string{}
	for _, s := range a.Sends {
		statuses[s.SinkID] = s.Status
	}
	if statuses["ok"] != "sent" || statuses["bad"] != "failed" {
		t.Fatalf("unexpected statuses: %v", statuses)
	}
}

func TestRunnerDryRunRecordsNothing(t *testing.T) {
	store := newTestStore(t)
	rule := config.Rule{ID: "r1", Sinks: []string{"s1"}}
	runner, err := NewRunner(store, &config.Config{Rules: []config.Rule{rule}}, nil, nil, map[string]sink.Sender{"s1": &fakeSink{}}, true, 0, 0)
	if err != nil {
		t.Fatalf("runner: %v", err)
	}
	if err := runner.handleEvents(context.Background(), []Event{{RuleID: "r1", TxHash: "0x1"}}); err != nil {
		t.Fatalf("handle: %v", err)
	}
	alerts, _ := store.ListAlerts(context.Background(), storage.AlertFilter{})
	if len(alerts) != 0 {
		t.Fatalf("dry-run must not write alerts, got %d", len(alerts))
	}
}
