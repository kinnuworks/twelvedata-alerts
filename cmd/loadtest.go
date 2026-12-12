package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

func init() {
	var url, token string
	var users, rulesPerUser, symbols, ticks int
	var keep bool
	cmd := &cobra.Command{
		Use:   "loadtest",
		Short: "Create many users and rules on EVAL: symbols, feed ticks, and report latency",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return loadtest(cmd.OutOrStdout(), url, token, users, rulesPerUser, symbols, ticks, keep)
		},
	}
	cmd.Flags().StringVar(&url, "url", "http://localhost:8080", "engine base URL")
	cmd.Flags().StringVar(&token, "token", "", "eval Bearer token")
	cmd.Flags().IntVar(&users, "users", 300, "traders")
	cmd.Flags().IntVar(&rulesPerUser, "rules", 10, "rules per trader")
	cmd.Flags().IntVar(&symbols, "symbols", 500, "EVAL: symbols")
	cmd.Flags().IntVar(&ticks, "ticks", 20, "ticks per symbol")
	cmd.Flags().BoolVar(&keep, "keep", false, "keep the rules afterwards (by default they are deleted)")
	root.AddCommand(cmd)
}

func post(client *http.Client, url, token string, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	return resp.StatusCode, out, err
}

func loadtest(w io.Writer, base, token string, users, perUser, nsym, nticks int, keep bool) error {
	client := &http.Client{Timeout: 60 * time.Second}
	run := time.Now().UnixNano()
	sym := func(i int) string { return fmt.Sprintf("EVAL:L%d-%d", run%100000, i) }
	ops := []string{"gt", "lt", "crosses_above", "crosses_below"}
	inds := []string{"sma", "ema", "rsi", "roc"}

	start := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	var created []string // "user/rule_id", for the clean-up
	sem := make(chan struct{}, 32)
	for u := range users {
		for k := range perUser {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				s := sym(rand.IntN(nsym))
				right := map[string]any{"value": 100 + rand.Float64()*10}
				if k%2 == 1 {
					right = map[string]any{"indicator": map[string]any{"name": inds[k%len(inds)], "interval": "1min", "time_period": 3 + k%5}}
				}
				body := map[string]any{"name": fmt.Sprintf("load %d", k), "symbols": []string{s}, "condition": map[string]any{"any": []any{
					map[string]any{"left": map[string]any{"price": map[string]any{}}, "op": ops[k%len(ops)], "right": right},
					map[string]any{"all": []any{map[string]any{"left": map[string]any{"price": map[string]any{}}, "op": "gt", "right": map[string]any{"value": 1e9}}}},
				}}}
				user := fmt.Sprintf("load-%d-%d", run%100000, u)
				code, out, err := post(client, base+"/users/"+user+"/rules", "", body)
				var res struct {
					RuleID string `json:"rule_id"`
				}
				mu.Lock()
				defer mu.Unlock()
				if err != nil || code != http.StatusCreated || json.Unmarshal(out, &res) != nil {
					failed++
					return
				}
				created = append(created, user+"/"+res.RuleID)
			}()
		}
	}
	wg.Wait()
	_, _ = fmt.Fprintf(w, "created %d rules for %d users on %d symbols in %s (%d failed)\n", users*perUser-failed, users, nsym, time.Since(start).Round(time.Millisecond), failed)

	// Ticks: one request per round, one tick per symbol per round, a minute apart so candles close.
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	var lat []time.Duration
	for r := range nticks {
		batch := make([]map[string]any, 0, nsym)
		for i := range nsym {
			batch = append(batch, map[string]any{"symbol": sym(i), "price": 100 + rand.Float64()*10, "timestamp": t0.Add(time.Duration(r) * time.Minute).Format(time.RFC3339Nano)})
		}
		t := time.Now()
		code, out, err := post(client, base+"/eval/ticks", token, map[string]any{"ticks": batch})
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("ticks round %d: %d %s %v", r, code, out, err)
		}
		lat = append(lat, time.Since(t))
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	total := nsym * nticks
	var sum time.Duration
	for _, l := range lat {
		sum += l
	}
	_, _ = fmt.Fprintf(w, "%d ticks in %d requests of %d: per request p50 %s, p99 %s, max %s; %.0f ticks/s through rules and storage\n",
		total, nticks, nsym, lat[len(lat)/2].Round(time.Millisecond), lat[len(lat)*99/100].Round(time.Millisecond), lat[len(lat)-1].Round(time.Millisecond),
		float64(total)/sum.Seconds())
	if keep {
		return nil
	}
	return deleteRules(w, client, base, created)
}

// deleteRules removes the rules the run created ("user/rule_id"), 32 at a time.
func deleteRules(w io.Writer, client *http.Client, base string, created []string) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	sem := make(chan struct{}, 32)
	for _, ur := range created {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			user, id, _ := strings.Cut(ur, "/")
			req, err := http.NewRequest(http.MethodDelete, base+"/users/"+user+"/rules/"+id, nil)
			if err == nil {
				var resp *http.Response
				if resp, err = client.Do(req); err == nil {
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						err = fmt.Errorf("status %d", resp.StatusCode)
					}
				}
			}
			if err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	_, _ = fmt.Fprintf(w, "deleted %d rules (%d failed)\n", len(created)-failed, failed)
	if failed > 0 {
		return fmt.Errorf("%d rules not deleted", failed)
	}
	return nil
}
