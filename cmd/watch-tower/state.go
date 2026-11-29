package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/devblac/watch-tower/internal/config"
	"github.com/devblac/watch-tower/internal/source/algorand"
	"github.com/devblac/watch-tower/internal/source/evm"
	"github.com/devblac/watch-tower/internal/storage"
	"github.com/spf13/cobra"
)

var (
	flagStateFormat  string
	flagStateOffline bool
	flagStateDB      string
)

func init() {
	stateCmd.Flags().StringVar(&flagStateFormat, "format", "table", "Output format: table|json")
	stateCmd.Flags().BoolVar(&flagStateOffline, "offline", false, "Do not query RPCs for the chain head (no lag)")
	stateCmd.Flags().StringVar(&flagStateDB, "db", "", "Database path (skips loading the config; implies --offline)")
}

var stateCmd = &cobra.Command{
	Use:   "state",
	Short: "Show cursors and processing lag per source",
	Long: `Show where each source's cursor is, and how far it trails the chain head.

Lag is measured against the current head, so a lag equal to the configured
confirmations is normal: watch-tower only processes confirmed blocks.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if flagStateFormat != "table" && flagStateFormat != "json" {
			return fmt.Errorf("unsupported format %q (want table or json)", flagStateFormat)
		}
		dbPath, cfg, err := resolveDBPath(flagStateDB)
		if err != nil {
			return err
		}
		store, err := openExistingStore(dbPath)
		if err != nil {
			return err
		}
		defer store.Close()

		var fetch headFetcher
		if !flagStateOffline && cfg != nil {
			fetch = rpcHead
		}
		rows, err := collectState(cmd.Context(), cfg, store, fetch)
		if err != nil {
			return err
		}
		if flagStateFormat == "json" {
			return writeStateJSON(cmd.OutOrStdout(), rows)
		}
		return writeStateTable(cmd.OutOrStdout(), rows)
	},
}

// headFetcher returns the current chain head height/round for a source.
type headFetcher func(ctx context.Context, src config.Source) (uint64, error)

// sourceState is one row of `watch-tower state`.
type sourceState struct {
	SourceID      string     `json:"source_id"`
	Type          string     `json:"type,omitempty"`
	Height        *uint64    `json:"height"`
	Hash          string     `json:"hash,omitempty"`
	UpdatedAt     *time.Time `json:"updated_at"`
	Head          *uint64    `json:"head"`
	Lag           *uint64    `json:"lag"`
	Confirmations *uint64    `json:"confirmations,omitempty"`
	Note          string     `json:"note,omitempty"`
}

const headTimeout = 5 * time.Second

// collectState merges configured sources with stored cursors. Sources come in
// config order, then cursors left over from sources no longer configured.
// A nil fetch skips head lookups.
func collectState(ctx context.Context, cfg *config.Config, store *storage.Store, fetch headFetcher) ([]sourceState, error) {
	cursors, err := store.ListCursors(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]storage.Cursor, len(cursors))
	for _, c := range cursors {
		byID[c.SourceID] = c
	}

	var rows []sourceState
	seen := map[string]bool{}
	if cfg != nil {
		for _, src := range cfg.Sources {
			seen[src.ID] = true
			row := sourceState{SourceID: src.ID, Type: src.Type}
			if conf, ok := cfg.Global.Confirmations[src.Type]; ok {
				c := conf
				row.Confirmations = &c
			}
			if c, ok := byID[src.ID]; ok {
				fillCursor(&row, c)
			} else {
				row.Note = "not started"
			}
			if fetch != nil {
				hctx, cancel := context.WithTimeout(ctx, headTimeout)
				head, err := fetch(hctx, src)
				cancel()
				if err != nil {
					row.Note = joinNote(row.Note, "head unavailable: "+err.Error())
				} else {
					row.Head = &head
					if row.Height != nil && head >= *row.Height {
						lag := head - *row.Height
						row.Lag = &lag
					}
				}
			}
			rows = append(rows, row)
		}
	}

	var orphans []storage.Cursor
	for _, c := range cursors {
		if !seen[c.SourceID] {
			orphans = append(orphans, c)
		}
	}
	sort.Slice(orphans, func(i, j int) bool { return orphans[i].SourceID < orphans[j].SourceID })
	for _, c := range orphans {
		row := sourceState{SourceID: c.SourceID}
		fillCursor(&row, c)
		if cfg != nil {
			row.Note = "not in config"
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func fillCursor(row *sourceState, c storage.Cursor) {
	h := c.Height
	row.Height = &h
	row.Hash = c.Hash
	if !c.UpdatedAt.IsZero() {
		t := c.UpdatedAt.UTC()
		row.UpdatedAt = &t
	}
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// rpcHead asks the source's node for its latest height/round.
func rpcHead(ctx context.Context, src config.Source) (uint64, error) {
	switch src.Type {
	case "evm":
		cli, err := evm.NewRPCClient(src.RPCURL)
		if err != nil {
			return 0, err
		}
		defer cli.Close()
		hdr, err := cli.HeaderByNumber(ctx, nil)
		if err != nil {
			return 0, err
		}
		return hdr.Number.Uint64(), nil
	case "algorand":
		cli, err := algorand.NewAlgodClient(src.AlgodURL)
		if err != nil {
			return 0, err
		}
		st, err := cli.Status().Do(ctx)
		if err != nil {
			return 0, err
		}
		return st.LastRound, nil
	default:
		return 0, fmt.Errorf("unsupported source type %q", src.Type)
	}
}

func writeStateJSON(w io.Writer, rows []sourceState) error {
	if rows == nil {
		rows = []sourceState{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

func writeStateTable(w io.Writer, rows []sourceState) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "No sources configured and no cursors stored.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tTYPE\tHEIGHT\tHEAD\tLAG\tCONF\tHASH\tUPDATED\tNOTE")
	for _, r := range rows {
		updated := "-"
		if r.UpdatedAt != nil {
			updated = r.UpdatedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.SourceID, dash(r.Type), optUint(r.Height), optUint(r.Head), optUint(r.Lag),
			optUint(r.Confirmations), dash(shortHash(r.Hash)), updated, r.Note)
	}
	return tw.Flush()
}

func optUint(v *uint64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%d", *v)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func shortHash(h string) string {
	if len(h) <= 14 {
		return h
	}
	return h[:8] + "…" + h[len(h)-4:]
}
