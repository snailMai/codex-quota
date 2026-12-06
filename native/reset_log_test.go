package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResetLogReader(t *testing.T) {
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	five := now.Add(2 * time.Hour).Unix()
	weekly := now.Add(3 * 24 * time.Hour).Unix()
	reader := resetLogReader{root: t.TempDir()}
	dir := filepath.Join(reader.root, now.Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf(`{"type":"event_msg","timestamp":%q,"payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"window_minutes":10080,"resets_at":%d},"secondary":{"window_minutes":300,"resets_at":%d}}}}`, now.Format(time.RFC3339), weekly, five)
	writeLog := func(name, account string) {
		t.Helper()
		meta := fmt.Sprintf(`{"type":"session_meta","payload":{"creator_account_id":%q,"originator":"Codex Desktop"}}`, account)
		partial := `{"type":"event_msg","payload":{"type":"token_count"`
		if err := os.WriteFile(filepath.Join(dir, name), []byte(meta+"\n"+record+"\n"+partial), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLog("rollout-first.jsonl", "test-account")
	q := quotas{Five: quotaWindow{percent: 50, valid: true}, Weekly: quotaWindow{percent: 55, valid: true}}
	snapshot := reader.read(now)
	got := snapshot.apply(q, now)
	if got.Five.resetAt != five || got.Weekly.resetAt != weekly || got.Five.percent != q.Five.percent {
		t.Fatalf("unexpected merge %+v", got)
	}
	expired := snapshot.apply(q, time.Unix(five, 0))
	if expired.Five.resetAt != 0 || expired.Weekly.resetAt != weekly {
		t.Fatalf("unexpected expired windows %+v", expired)
	}
	writeLog("rollout-other.jsonl", "other-account")
	if got := reader.read(now); !got.recordedAt.IsZero() {
		t.Fatalf("expected no timestamp when desktop accounts disagree, got %+v", got)
	}
}
