package rule

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"tripwire/platform/db"
)

// A stored rule that today's validation rejects (validation got stricter after it was saved) must
// not stop the engine from starting: the other rules load, and the error names the one left out.
func TestAllSkipsRulesThatNoLongerCompile(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	repo := NewRepository(d)
	good, err := Compile(Spec{Symbols: []string{"AAPL"}, Condition: json.RawMessage(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`)})
	if err != nil {
		t.Fatal(err)
	}
	good.ID, good.UserID = "r_good", "u"
	if err := repo.Insert(ctx, good); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO rules (id, user_id, name, symbols, condition, mode, created_at) VALUES ('r_old', 'u', 'old', '["AAPL"]', '{"left":{"indicator":{"name":"rsi","interval":"1day","outputsize":3}},"op":"lt","right":{"value":30}}', 'daily', 1)`); err != nil {
		t.Fatal(err)
	}
	rules, err := repo.All(ctx)
	var skipped *SkippedError
	if !errors.As(err, &skipped) || len(skipped.IDs) != 1 || skipped.IDs[0] != "r_old" {
		t.Fatalf("err %v, want a SkippedError naming r_old", err)
	}
	if len(rules) != 1 || rules[0].ID != "r_good" {
		t.Fatalf("loaded %d rules, want only r_good", len(rules))
	}
}
