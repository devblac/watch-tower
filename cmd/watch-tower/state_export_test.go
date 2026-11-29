package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devblac/watch-tower/internal/config"
	"github.com/devblac/watch-tower/internal/storage"
)

func seedStore(t *testing.T) (string, *storage.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wt.db")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.UpsertCursor(ctx, "evm_main", 1000, "0x1111111111111111111111111111111111111111111111111111111111111111"))
	must(store.UpsertCursor(ctx, "old_source", 5, "OLD"))
	at := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	must(store.InsertAlert(ctx, storage.Alert{ID: "a1", RuleID: "whale", TxHash: "0xabc", PayloadJSON: `{"height":990}`, CreatedAt: at}))
	must(store.InsertSend(ctx, storage.Send{AlertID: "a1", SinkID: "slack", Status: "sent", CreatedAt: at}))
	must(store.InsertAlert(ctx, storage.Alert{ID: "a2", RuleID: "other", CreatedAt: at.Add(time.Minute)}))
	return path, store
}

func TestCollectState(t *testing.T) {
	_, store := seedStore(t)
	cfg := &config.Config{
		Global: config.GlobalConfig{Confirmations: map[string]uint64{"evm": 12}},
		Sources: []config.Source{
			{ID: "evm_main", Type: "evm"},
			{ID: "algo_main", Type: "algorand"},
		},
	}
	fetch := func(_ context.Context, src config.Source) (uint64, error) {
		if src.ID == "algo_main" {
			return 0, errors.New("connection refused")
		}
		return 1012, nil
	}

	rows, err := collectState(context.Background(), cfg, store, fetch)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %+v", rows)
	}

	evmRow, algoRow, orphan := rows[0], rows[1], rows[2]
	if evmRow.SourceID != "evm_main" || *evmRow.Height != 1000 || *evmRow.Head != 1012 || *evmRow.Lag != 12 || *evmRow.Confirmations != 12 {
		t.Fatalf("unexpected evm row: %+v", evmRow)
	}
	if algoRow.Height != nil || algoRow.Head != nil || !strings.Contains(algoRow.Note, "not started") || !strings.Contains(algoRow.Note, "connection refused") {
		t.Fatalf("unexpected algo row: %+v", algoRow)
	}
	if orphan.SourceID != "old_source" || orphan.Note != "not in config" {
		t.Fatalf("unexpected orphan row: %+v", orphan)
	}

	var table bytes.Buffer
	if err := writeStateTable(&table, rows); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SOURCE", "evm_main", "1012", "0x111111…1111", "not in config"} {
		if !strings.Contains(table.String(), want) {
			t.Errorf("table missing %q:\n%s", want, table.String())
		}
	}
}

func TestCollectState_OfflineWithoutConfig(t *testing.T) {
	_, store := seedStore(t)
	rows, err := collectState(context.Background(), nil, store, nil)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(rows) != 2 || rows[0].SourceID != "evm_main" || rows[0].Head != nil || rows[0].Note != "" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

// runCLI executes the root command and restores flag globals afterwards.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Cleanup(func() {
		flagStateFormat, flagStateOffline, flagStateDB = "table", false, ""
		flagExportFormat, flagExportDB, flagExportOut = "json", "", ""
		flagExportRule, flagExportSince, flagExportLimit = "", "", 0
	})
	var out bytes.Buffer
	rootCmd.SilenceErrors, rootCmd.SilenceUsage = true, true
	rootCmd.SetOut(&out)
	rootCmd.SetArgs(args)
	defer rootCmd.SetArgs(nil)
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestExportAlertsJSON(t *testing.T) {
	path, _ := seedStore(t)
	out, err := runCLI(t, "export", "alerts", "--db", path)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	var got []alertJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	var compact bytes.Buffer
	if len(got) == 2 {
		_ = json.Compact(&compact, got[0].Payload)
	}
	if len(got) != 2 || got[0].ID != "a1" || compact.String() != `{"height":990}` {
		t.Fatalf("unexpected alerts: %+v", got)
	}
	if len(got[0].Sends) != 1 || got[0].Sends[0].Status != "sent" || len(got[1].Sends) != 0 {
		t.Fatalf("unexpected sends: %+v", got)
	}
}

func TestExportAlertsCSVWithFiltersToFile(t *testing.T) {
	path, _ := seedStore(t)
	outFile := filepath.Join(t.TempDir(), "alerts.csv")
	if _, err := runCLI(t, "export", "alerts", "--db", path, "--format", "csv", "--rule", "whale", "-o", outFile); err != nil {
		t.Fatalf("export: %v", err)
	}
	f, err := os.Open(outFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(records) != 2 || records[1][0] != "a1" || records[1][5] != "slack:sent" || records[1][4] != "2026-05-06T07:08:09Z" {
		t.Fatalf("unexpected csv: %v", records)
	}
}

func TestExportCursorsCSV(t *testing.T) {
	path, _ := seedStore(t)
	out, err := runCLI(t, "export", "cursors", "--db", path, "--format", "csv")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(records) != 3 || records[1][0] != "evm_main" || records[1][1] != "1000" {
		t.Fatalf("unexpected csv: %v", records)
	}
}

func TestStateJSONFromDB(t *testing.T) {
	path, _ := seedStore(t)
	out, err := runCLI(t, "state", "--db", path, "--format", "json")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	var rows []sourceState
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if len(rows) != 2 || *rows[0].Height != 1000 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestReadCommandsRejectMissingDBAndBadFormat(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.db")
	if _, err := runCLI(t, "state", "--db", missing); err == nil || !strings.Contains(err.Error(), "no database") {
		t.Fatalf("expected missing db error, got %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("state must not create the database")
	}
	path, _ := seedStore(t)
	if _, err := runCLI(t, "export", "alerts", "--db", path, "--format", "xml"); err == nil {
		t.Fatalf("expected format error")
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if got, err := parseSince("24h", now); err != nil || !got.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("duration: %v %v", got, err)
	}
	if got, err := parseSince("2025-12-31T00:00:00Z", now); err != nil || got.Day() != 31 {
		t.Fatalf("rfc3339: %v %v", got, err)
	}
	if _, err := parseSince("yesterday", now); err == nil {
		t.Fatalf("expected error")
	}
	if _, err := parseSince("-1h", now); err == nil {
		t.Fatalf("expected error for negative duration")
	}
}
