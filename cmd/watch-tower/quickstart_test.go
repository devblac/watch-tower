package main

import (
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	quickstartHead  = 1100
	whaleBlock      = 600 // hundreds of blocks into the backlog
	smallBlock      = 601
	quickstartTopic = "Transfer(address,address,uint256)"
)

var whaleTx = common.HexToHash("0xabc123")

// TestQuickstart follows the README: it runs the documented config, unmodified,
// through `validate` and `run --once` against a fake Ethereum node and Slack.
func TestQuickstart(t *testing.T) {
	example, err := os.ReadFile("../../examples/evm_usdc_whale/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		config string
		want   []string
	}{
		{"readme", readmeQuickstartConfig(t), []string{"Large USDC transfer: " + whaleTx.Hex()}},
		{"example", string(example), []string{
			"Amount: 2000000000000",
			"From: " + common.HexToAddress("0x01").Hex(),
			"Tx: " + whaleTx.Hex(),
			"Block: 600",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slack := startQuickstart(t, tt.config)

			runCLI(t, "validate", "-c", "config.yaml")

			runCLI(t, "run", "-c", "config.yaml", "--once", "--dry-run")
			if got := slack.messages(); len(got) != 0 {
				t.Fatalf("dry run sent alerts: %v", got)
			}

			// The dry run must not use up the backlog.
			runCLI(t, "run", "-c", "config.yaml", "--once")
			got := slack.messages()
			if len(got) != 1 {
				t.Fatalf("got %d alerts, want 1: %v", len(got), got)
			}
			for _, want := range tt.want {
				if !strings.Contains(got[0], want) {
					t.Errorf("alert %q does not contain %q", got[0], want)
				}
			}

			runCLI(t, "run", "-c", "config.yaml", "--once")
			if got := slack.messages(); len(got) != 1 {
				t.Fatalf("second run repeated the alert: %v", got)
			}
		})
	}
}

// readmeQuickstartConfig returns the first YAML block of the README.
func readmeQuickstartConfig(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "```yaml\n")
	if !ok {
		t.Fatal("README has no yaml block")
	}
	cfg, _, _ := strings.Cut(rest, "```")
	return cfg
}

type fakeSlack struct {
	mu   sync.Mutex
	msgs []string
}

func (f *fakeSlack) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.msgs...)
}

func (f *fakeSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct{ Text string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, body.Text)
}

// startQuickstart writes the config to a fresh working directory and points
// its environment variables at fake servers.
func startQuickstart(t *testing.T, config string) *fakeSlack {
	t.Helper()
	slack := &fakeSlack{}
	slackSrv := httptest.NewServer(slack)
	t.Cleanup(slackSrv.Close)
	node := httptest.NewServer(fakeNode())
	t.Cleanup(node.Close)
	t.Setenv("EVM_RPC_URL", node.URL)
	t.Setenv("SLACK_WEBHOOK_URL", slackSrv.URL)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	return slack
}

func runCLI(t *testing.T, args ...string) {
	t.Helper()
	flagOnce, flagDryRun = false, false // cobra keeps flag values between runs
	rootCmd.SetArgs(args)
	rootCmd.SetOut(io.Discard)
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("watch-tower %s: %v", strings.Join(args, " "), err)
	}
}

// fakeNode serves a linked chain with one 2M USDC and one 500 USDC transfer.
func fakeNode() http.Handler {
	headers := make([]*types.Header, quickstartHead+1)
	for i := range headers {
		headers[i] = &types.Header{Number: big.NewInt(int64(i)), Difficulty: big.NewInt(0)}
		if i > 0 {
			headers[i].ParentHash = headers[i-1].Hash()
		}
	}
	transfer := func(block uint64, tx common.Hash, amount int64) types.Log {
		return types.Log{
			Address: common.HexToAddress("0xA0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"),
			Topics: []common.Hash{
				crypto.Keccak256Hash([]byte(quickstartTopic)),
				common.HexToHash("0x01"),
				common.HexToHash("0x02"),
			},
			Data:        common.LeftPadBytes(big.NewInt(amount).Bytes(), 32),
			BlockNumber: block,
			TxHash:      tx,
		}
	}
	logs := []types.Log{
		transfer(whaleBlock, whaleTx, 2_000_000_000_000),
		transfer(smallBlock, common.HexToHash("0xdef"), 500_000_000),
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var result any
		switch req.Method {
		case "eth_chainId":
			result = "0x1"
		case "eth_getBlockByNumber":
			var tag string
			_ = json.Unmarshal(req.Params[0], &tag)
			height := uint64(quickstartHead)
			if tag != "latest" {
				height = hexutil.MustDecodeUint64(tag)
			}
			result = headers[height]
		case "eth_getLogs":
			var q struct{ FromBlock, ToBlock hexutil.Uint64 }
			_ = json.Unmarshal(req.Params[0], &q)
			found := []types.Log{}
			for _, l := range logs {
				if l.BlockNumber >= uint64(q.FromBlock) && l.BlockNumber <= uint64(q.ToBlock) {
					found = append(found, l)
				}
			}
			result = found
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	})
}
