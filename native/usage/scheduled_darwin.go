package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "--scheduled-sync" {
		syscall.Umask(0077)
		os.Exit(scheduled())
	}
}
func scheduled() (code int) {
	only := len(os.Args) == 3 && os.Args[2] == "--cache-only"
	if len(os.Args) != 2 && !only {
		return 2
	}
	dir, e := usageDir()
	if e != nil {
		return 2
	}
	status := map[string]any{"At": time.Now().Format(time.RFC3339), "CacheOnly": only}
	defer func() { status["Exit"] = code; _ = writeJSON(filepath.Join(dir, "sync-status.json"), status) }()
	private := func(name string) []byte {
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) || st.Size() > 65536 {
			return nil
		}
		b, _ := os.ReadFile(path)
		return b
	}
	var cfg struct{ Account, Directory string }
	secret := strings.TrimSpace(string(private("pairing-code.txt")))
	if json.Unmarshal(private("sync.json"), &cfg) != nil || !idPattern.MatchString(secret) || len(cfg.Account) != 12 || !idPattern.MatchString(cfg.Account+strings.Repeat("0", 52)) {
		return 2
	}
	resolved, e := filepath.EvalSymlinks(cfg.Directory)
	if e != nil || resolved != cfg.Directory || !filepath.IsAbs(resolved) {
		return 4
	}
	if _, e = os.ReadDir(resolved); e != nil {
		status["Stage"] = "directory"
		status["PermissionDenied"] = os.IsPermission(e)
		return 4
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return 2
	}
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		root = filepath.Join(home, ".codex")
	}
	db, e := localDB()
	if e != nil {
		return 5
	}
	defer db.close()
	var d Dataset
	if only {
		d, e = readCheckpoints(db, root)
	} else {
		d, e = readLogs(db, root)
	}
	status["Stage"] = "checkpoints"
	status["Files"] = d.Files
	status["Bad"] = d.Bad
	status["Partial"] = d.Partial
	if e != nil || d.Bad+d.Partial > 0 {
		return 5
	}
	aliases, e := aliasFile()
	if e != nil {
		return 5
	}
	q := Query{Account: cfg.Account, Start: "2000-01-01", End: "2100-01-01", Aliases: aliases}
	var account string
	for _, a := range d.Accounts {
		if strings.HasPrefix(a, q.Account) {
			if account != "" {
				return 5
			}
			account = a
		}
	}
	if account == "" {
		return 5
	}
	check := reconcile(d.Rows, account)
	if len(check.Rows) == 0 || check.Gaps+check.Conflicts > 0 {
		return 5
	}
	q.Sync = true
	q.Secret = secret
	q.Directory = cfg.Directory
	d.View = &viewCache{}
	r := buildReport(db, d, q)
	status["Stage"] = "exchange"
	status["Status"] = r.Status
	status["History"] = r.HistoryStatus
	status["Responses"] = r.Summary.Responses
	status["Issues"] = r.Anomalies
	if r.Error != "" || r.Account != cfg.Account || r.Summary.Responses == 0 || r.Conflicts+r.Gaps > 0 {
		return 5
	}
	if !strings.HasPrefix(r.Status, "本地同步目录已读取") || strings.Contains(r.Status, "写入失败") {
		return 6
	}
	q.Comprehensive = true
	c := buildReport(db, d, q)
	status["Strict"] = r.Summary.Total
	status["Comprehensive"] = c.Summary.Total
	status["StrictDigest"] = r.ResponseDigest
	status["ComprehensiveDigest"] = c.ResponseDigest
	status["Stage"] = "complete"
	if strings.Contains(r.HistoryStatus, "失败") || strings.Contains(r.HistoryStatus, "暂停") {
		return 7
	}
	return 0
}
