package sink

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestTemplateVariables(t *testing.T) {
	from := common.HexToAddress("0xA0b86991c6218b36c1d19d4a2e9eb0ce3606eb48")
	payload := EventPayload{
		RuleID: "r1", Chain: "evm", TxHash: "0xabc", Height: 7, AppID: 42,
		Args: map[string]any{"value": big.NewInt(1_000_000), "from": from},
	}
	tests := []struct{ tmpl, want string }{
		{"{{rule_id}} {{chain}} {{txhash}} {{height}} {{app_id}}", "r1 evm 0xabc 7 42"},
		{"{{value}} from {{from}}", "1000000 from " + from.Hex()},
		{"{{short_addr from}}", "0xA0b8...eB48"},
		{"{{.RuleID}} {{.TxHash}}", "r1 0xabc"},
		{`{{if eq chain "evm"}}{{printf "%s!" chain}}{{end}}`, "evm!"},
		{"{{typo}} {{txhash}}", "<no value> 0xabc"},
		{"{{.Args | toJson}}", `{"from":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","value":1000000}`},
		{"", "ALERT r1 evm 0xabc"},
	}
	for _, tt := range tests {
		t.Run(tt.tmpl, func(t *testing.T) {
			m, err := parseTemplate(tt.tmpl)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got, err := m.execute(payload)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}

	m, err := parseTemplate("{{pretty_json}}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got, err := m.execute(payload); err != nil || !contains(got, `"TxHash": "0xabc"`) {
		t.Errorf("pretty_json = %q, err %v", got, err)
	}
}

func TestSendRetriesWhenRateLimited(t *testing.T) {
	calls, limited := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= limited {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer server.Close()
	sender, err := NewSlackSender(server.URL, "msg")
	if err != nil {
		t.Fatal(err)
	}

	limited = 2
	if err := sender.Send(context.Background(), EventPayload{}); err != nil || calls != 3 {
		t.Fatalf("calls = %d, err = %v; want 3 calls and no error", calls, err)
	}

	calls, limited = 0, 1000
	if err := sender.Send(context.Background(), EventPayload{}); err == nil || calls != maxSendAttempts {
		t.Fatalf("calls = %d, err = %v; want %d calls and an error", calls, err, maxSendAttempts)
	}
}
