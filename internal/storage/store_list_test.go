package storage

import (
	"context"
	"testing"
	"time"
)

func TestListCursors(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	if got, err := store.ListCursors(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty store: got %v, err %v", got, err)
	}
	if err := store.UpsertCursor(ctx, "evm_main", 100, "0xaa"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertCursor(ctx, "algo_main", 7, "BB"); err != nil {
		t.Fatal(err)
	}

	got, err := store.ListCursors(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 || got[0].SourceID != "algo_main" || got[1].SourceID != "evm_main" {
		t.Fatalf("unexpected cursors: %+v", got)
	}
	if got[1].Height != 100 || got[1].Hash != "0xaa" {
		t.Fatalf("unexpected evm cursor: %+v", got[1])
	}
	if got[1].UpdatedAt.IsZero() || time.Since(got[1].UpdatedAt) > time.Hour {
		t.Fatalf("updated_at not parsed: %v", got[1].UpdatedAt)
	}
}

func TestListAlertsWithSendsAndFilters(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	alerts := []Alert{
		{ID: "a1", RuleID: "whale", TxHash: "0x1", PayloadJSON: `{"n":1}`, CreatedAt: base},
		{ID: "a2", RuleID: "app", TxHash: "0x2", CreatedAt: base.Add(time.Hour)},
		{ID: "a3", RuleID: "whale", TxHash: "0x3", CreatedAt: base.Add(2 * time.Hour)},
	}
	for _, a := range alerts {
		if err := store.InsertAlert(ctx, a); err != nil {
			t.Fatalf("insert %s: %v", a.ID, err)
		}
	}
	if err := store.InsertSend(ctx, Send{AlertID: "a1", SinkID: "slack", Status: "sent", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertSend(ctx, Send{AlertID: "a1", SinkID: "webhook", Status: "failed", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}

	all, err := store.ListAlerts(ctx, AlertFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 3 || all[0].ID != "a1" || all[2].ID != "a3" {
		t.Fatalf("unexpected order: %+v", all)
	}
	if !all[0].CreatedAt.Equal(base) {
		t.Fatalf("created_at = %v, want %v", all[0].CreatedAt, base)
	}
	if len(all[0].Sends) != 2 || all[0].Sends[0].SinkID != "slack" || all[0].Sends[1].Status != "failed" {
		t.Fatalf("unexpected sends: %+v", all[0].Sends)
	}
	if len(all[1].Sends) != 0 {
		t.Fatalf("a2 should have no sends: %+v", all[1].Sends)
	}

	byRule, _ := store.ListAlerts(ctx, AlertFilter{RuleID: "whale"})
	if len(byRule) != 2 {
		t.Fatalf("rule filter: got %d", len(byRule))
	}
	since, _ := store.ListAlerts(ctx, AlertFilter{Since: base.Add(30 * time.Minute)})
	if len(since) != 2 || since[0].ID != "a2" {
		t.Fatalf("since filter: %+v", since)
	}
	limited, _ := store.ListAlerts(ctx, AlertFilter{Limit: 1})
	if len(limited) != 1 || limited[0].ID != "a3" {
		t.Fatalf("limit should keep most recent: %+v", limited)
	}
}
