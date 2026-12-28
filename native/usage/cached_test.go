package main

import (
	"path/filepath"
	"testing"
)

func TestOfflineCheckpoints(t *testing.T) {
	root, db := fixture(t)
	load(t, db, root)
	meta, err := openDB(filepath.Join(root, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer meta.close()
	for _, stmt := range []string{"create table threads(id text,rollout_path text)", `insert into threads values('one','C:\old\sessions\item.jsonl'),('two','C:\old\sessions\missing.jsonl')`} {
		if _, err := meta.query(stmt, nil); err != nil {
			t.Fatal(err)
		}
	}
	key := "usage-projects-v2:" + filepath.Join(root, "sessions", "item.jsonl")
	state := State{Thread: digest("one"), Rows: []Local{{Event: Event{ID: digest("r"), Thread: digest("one"), Turn: digest("turn"), Usage: Tokens{Input: 10, Total: 10}}, End: 10, Account: digest("a")}}}
	if err := db.save(key+".zst", state); err != nil {
		t.Fatal(err)
	}
	if err := db.save(key, state); err != nil {
		t.Fatal(err)
	}
	d, err := readCheckpoints(db, root)
	if err != nil || d.Files != 1 || len(d.Rows) != 1 || d.Rows[0].Usage.Total != 10 || len(d.problems) == 0 {
		t.Fatalf("files=%d rows=%d issues=%d err=%v", d.Files, len(d.Rows), len(d.problems), err)
	}
	state.Rows[0].ID = digest("other")
	if err := db.save(key, state); err != nil {
		t.Fatal(err)
	}
	if _, err := readCheckpoints(db, root); err == nil {
		t.Fatal("conflicting checkpoints accepted")
	}
}
