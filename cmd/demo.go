package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"tripwire/app/rule"
)

// demoRules are a showcase trader's rules: crypto streams that fire within minutes at any hour,
// a forex level, daily rules on stocks with a backtest, earnings and news.
var demoRules = []map[string]any{
	{"name": "BTC momentum turns up", "symbols": []string{"BTC/USD"}, "condition": json.RawMessage(`{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"ema","interval":"1min","time_period":9}}}`)},
	{"name": "ETH RSI back above 50", "symbols": []string{"ETH/USD"}, "condition": json.RawMessage(`{"left":{"indicator":{"name":"rsi","interval":"1min","time_period":14}},"op":"crosses_above","right":{"value":50}}`)},
	{"name": "Crypto MACD flips positive", "symbols": []string{"BTC/USD", "ETH/USD", "SOL/USD"}, "condition": json.RawMessage(`{"left":{"indicator":{"name":"macd","interval":"5min","output":"macd_hist"}},"op":"crosses_above","right":{"value":0}}`)},
	{"name": "EUR/USD breaks its upper band", "symbols": []string{"EUR/USD"}, "condition": json.RawMessage(`{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"bbands","interval":"5min","time_period":20,"output":"upper_band"}}}`)},
	{"name": "Oversold big tech (daily)", "symbols": []string{"AAPL", "MSFT", "NVDA"}, "condition": json.RawMessage(`{"all":[{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":40}},{"left":{"price":{}},"op":"lt","right":{"indicator":{"name":"sma","interval":"1day","time_period":50}}}]}`)},
	{"name": "Earnings beat by 5%+", "symbols": []string{"AAPL", "MSFT", "NVDA", "AMZN"}, "condition": json.RawMessage(`{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":5}}`)},
	{"name": "Fresh news", "symbols": []string{"NVDA", "TSLA"}, "condition": json.RawMessage(`{"left":{"news":{}},"op":"gt","right":{"value":0}}`)},
}

func init() {
	var url, user string
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Give a trader a showcase set of rules (crypto, forex, daily, earnings, news) on a running engine",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return seedDemo(cmd.OutOrStdout(), url, user)
		},
	}
	cmd.Flags().StringVar(&url, "url", "http://localhost:8080", "engine base URL")
	cmd.Flags().StringVar(&user, "user", "demo-desk", "trader to seed (rules with the same name are kept, not added twice)")
	root.AddCommand(cmd)
}

func seedDemo(w io.Writer, base, user string) error {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(base + "/users/" + user + "/rules")
	if err != nil {
		return err
	}
	var have struct {
		Rules []struct {
			Name string `json:"name"`
		} `json:"rules"`
	}
	err = json.NewDecoder(resp.Body).Decode(&have)
	_ = resp.Body.Close()
	if err != nil {
		return fmt.Errorf("list rules: %w", err)
	}
	exists := map[string]bool{}
	for _, r := range have.Rules {
		exists[r.Name] = true
	}
	for _, r := range demoRules {
		name := r["name"].(string)
		if exists[name] {
			_, _ = fmt.Fprintf(w, "kept     %s\n", name)
			continue
		}
		code, body, err := post(client, base+"/users/"+user+"/rules", "", r)
		if err != nil {
			return err
		}
		if code != http.StatusCreated {
			return fmt.Errorf("%s: %d %s", name, code, body)
		}
		_, _ = fmt.Fprintf(w, "created  %s\n", name)
	}
	_, _ = fmt.Fprintf(w, "open %s/ and pick trader %q\n", base, user)
	return nil
}

// keepDemo puts back any of the showcase trader's rules that are missing, now and every 10
// minutes: the API is public, so anyone can delete them, and judges are pointed at this trader.
func keepDemo(ctx context.Context, log *slog.Logger, rules *rule.Service, user string) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		have, err := rules.List(ctx, user)
		if err == nil {
			exists := map[string]bool{}
			for _, r := range have {
				exists[r.Name] = true
			}
			for _, d := range demoRules {
				name := d["name"].(string)
				if exists[name] {
					continue
				}
				spec := rule.Spec{Name: name, Symbols: d["symbols"].([]string), Condition: d["condition"].(json.RawMessage)}
				if _, err := rules.Create(ctx, user, spec); err != nil {
					log.Warn("demo rule", "name", name, "err", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
