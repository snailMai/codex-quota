package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

var shanghai = time.FixedZone("Asia/Shanghai", 8*3600)
var labelPattern = regexp.MustCompile("^[a-zA-Z0-9._-]{1,80}$")

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

type Tokens struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Write  int64 `json:"cache_write_input_tokens"`
	Output int64 `json:"output_tokens"`
	Reason int64 `json:"reasoning_output_tokens"`
	Total  int64 `json:"total_tokens"`
}

func (v Tokens) valid() bool {
	return v.Total > 0 && v.Total <= 1e12 && v.Input >= 0 && v.Output >= 0 && v.Input <= v.Total && v.Output <= v.Total && v.Input+v.Output == v.Total &&
		v.Cached >= -1 && v.Cached <= v.Input && v.Reason >= -1 && v.Reason <= v.Output && v.Write >= -1 && v.Write <= v.Input
}

func (v *Tokens) UnmarshalJSON(data []byte) error {
	type values Tokens
	raw := values{-1, -1, -1, -1, -1, -1}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*v = Tokens(raw)
	return nil
}

type Event struct {
	Tier                                             string `json:",omitempty"`
	ID, Thread, Turn, Model, Effort, Project, Source string
	At                                               int64
	Usage                                            Tokens
}

type Local struct {
	Event
	Account, Root, Folder, Repo, Rule string
	Hint                              ProjectHint
	End                               int64
	Legacy                            bool
}
type Context struct{ Model, Effort, Root, Project, Folder, Repo string }
type State struct {
	cwd                                       string
	ContextOffset                             int64
	Hints                                     map[string]ProjectHint
	Observations                              []Observation
	Size, Modified, Offset                    int64
	Head, Tail, Account, Thread, Source, Turn string
	Context                                   Context
	Previous                                  Tokens
	Uncertain, Inherited                      bool
	Rows                                      []Local
	Skipped, Invalid                          int
}

func project(cwd string) (string, string, string) {
	path := localPath(cwd)
	if path == "" {
		return "", "未分类", ""
	}
	for dir := path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return digest(dir), filepath.Base(dir), repositoryID(dir)
		}
	}
	return digest(path), "未分类", ""
}
func safeLabel(v string) string {
	if !labelPattern.MatchString(v) || strings.HasPrefix(strings.ToLower(v), "sk-") {
		return "未知"
	}
	return v
}

func (s *State) consume(line []byte) {
	// 先剔除非统计事件，不保存聊天内容或工具参数。
	if !bytes.Contains(line, []byte(`"custom_tool_call"`)) && !bytes.Contains(line, []byte(`"function_call"`)) && !bytes.Contains(line, []byte(`"token_usage_record"`)) && !bytes.Contains(line, []byte(`"token_count"`)) &&
		!bytes.Contains(line, []byte(`"turn_context"`)) && !bytes.Contains(line, []byte(`"session_meta"`)) {
		if !json.Valid(line) {
			s.Invalid++
			s.Uncertain = true
			s.Account = ""
			s.Thread = ""
			s.Turn = ""
		}
		return
	}
	var e struct {
		Type, Timestamp string
		Payload         json.RawMessage
	}
	if json.Unmarshal(line, &e) != nil {
		s.Thread = ""
		s.Account = ""
		s.Invalid++
		s.Uncertain = true
		s.Turn = ""
		return
	}
	switch e.Type {
	case "response_item":
		s.tool(e.Payload)
	case "session_meta":
		var m struct {
			ID, Cwd string
			Account string `json:"creator_account_id"`
			Source  string `json:"thread_source"`
			Parent  string `json:"parent_thread_id"`
			Fork    string `json:"forked_from_id"`
		}
		if json.Unmarshal(e.Payload, &m) != nil || m.ID == "" {
			s.Invalid++
			s.Account = ""
			s.Thread = ""
			s.Uncertain = true
			return
		}
		if s.Thread != "" {
			s.Uncertain = true
		}
		s.Thread = digest(m.ID)
		s.Account = ""
		s.Turn = ""
		s.Context = Context{}
		if m.Account != "" {
			s.Account = digest(m.Account)
		}
		s.Inherited = m.Parent != "" || m.Fork != ""
		s.Source = "未知"
		switch m.Source {
		case "user":
			s.Source = "用户线程"
		case "subagent":
			s.Source = "子 Agent"
		case "guardian_review":
			s.Source = "系统审核"
		case "automation", "scheduled":
			s.Source = "自动化"
		}
		if m.Parent != "" {
			s.Source = "子 Agent"
		}
	case "turn_context":
		var c struct {
			Model, Effort, Cwd string
			Turn               string `json:"turn_id"`
		}
		s.Turn = ""
		s.Context = Context{}
		if json.Unmarshal(e.Payload, &c) != nil || c.Turn == "" {
			s.Invalid++
			return
		}
		s.Turn = digest(c.Turn)
		s.cwd = localPath(c.Cwd)
		s.ContextOffset = s.Offset
		root, name, repo := project(c.Cwd)
		s.Context = Context{Model: safeLabel(c.Model), Effort: safeLabel(c.Effort), Root: root, Project: name, Repo: repo}
		if root != "" && name == "未分类" {
			s.Context.Folder = filepath.Base(c.Cwd)
		}
	case "token_usage_record", "event_msg":
		var p struct {
			Rates    rates `json:"rate_limits"`
			Type     string
			Thread   string `json:"thread_id"`
			Turn     string `json:"turn_id"`
			Response string `json:"response_id"`
			Model    string
			Usage    Tokens
			End      Tokens `json:"turn_token_usage"`
			Info     *struct {
				Current Tokens `json:"total_token_usage"`
				Last    Tokens `json:"last_token_usage"`
			}
		}
		if json.Unmarshal(e.Payload, &p) != nil {
			s.Invalid++
			s.Uncertain = true
			return
		}
		if e.Type == "event_msg" && p.Type != "token_count" {
			return
		}
		stamp, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil || stamp.UnixMilli() <= 0 || s.Thread == "" {
			s.Skipped++
			s.Uncertain = true
			return
		}
		row := Local{Account: s.Account, Event: Event{Thread: s.Thread, Turn: s.Turn, Source: s.Source, At: stamp.UnixMilli()}}
		if e.Type == "token_usage_record" {
			if p.Response == "" || p.Thread == "" || p.Turn == "" || !p.Usage.valid() {
				s.Skipped++
				return
			}
			row.ID = digest(p.Response)
			row.Thread = digest(p.Thread)
			row.Turn = digest(p.Turn)
			row.Usage = p.Usage
			row.End = p.End.Total
			if row.Thread != s.Thread {
				s.Skipped++
				return
			}
		} else {
			s.observe(stamp, p.Rates)
			if p.Info == nil || s.Uncertain || s.Inherited || s.Turn == "" {
				s.Skipped++
				return
			}
			a, b := p.Info.Current, s.Previous
			if a == b {
				return
			}
			d := Tokens{a.Input - b.Input, a.Cached - b.Cached, a.Write - b.Write, a.Output - b.Output, a.Reason - b.Reason, a.Total - b.Total}
			if !a.valid() || !d.valid() || d != p.Info.Last || d.Cached < 0 || d.Reason < 0 || d.Write < 0 {
				s.Uncertain = true
				s.Skipped++
				return
			}
			s.Previous = a
			raw, _ := json.Marshal(a)
			row.Legacy = true
			row.Usage = d
			row.ID = digest(s.Thread + s.Turn + string(raw))
		}
		row.Model = "未知"
		row.Effort = "未知"
		row.Project = "未分类"
		if row.Turn == s.Turn {
			row.Model = s.Context.Model
			row.Effort = s.Context.Effort
			row.Repo = s.Context.Repo
			row.Root = s.Context.Root
			row.Folder = s.Context.Folder
			row.Project = s.Context.Project
		}
		if p.Model != "" {
			row.Model = safeLabel(p.Model)
		}
		s.Rows = append(s.Rows, row)
	}
}

func boundary(f *os.File, start, length int64) string {
	data := make([]byte, length)
	if _, err := f.ReadAt(data, start); err != nil {
		return ""
	}
	return digest(string(data))
}

func scan(path string, old State) (State, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return old, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return old, false, err
	}
	size, modified := info.Size(), info.ModTime().UnixNano()
	compressed := strings.HasSuffix(path, ".zst")
	check := min(old.Size, 4096)
	intact := old.Head != "" && size >= old.Size && boundary(f, 0, check) == old.Head && boundary(f, old.Size-check, check) == old.Tail
	if intact && old.Size == size && old.Modified == modified {
		return old, false, nil
	}
	var s State
	if intact && !compressed && size > old.Size {
		s = old
		// Recover relative path context after restart without persisting an absolute path.
		if s.Turn != "" && s.ContextOffset < s.Offset {
			line, _ := bufio.NewReader(io.NewSectionReader(f, s.ContextOffset, min(s.Offset-s.ContextOffset, 1<<20))).ReadBytes('\n')
			var ctx struct {
				Payload struct {
					Cwd  string
					Turn string `json:"turn_id"`
				}
			}
			if json.Unmarshal(line, &ctx) == nil && digest(ctx.Payload.Turn) == s.Turn {
				s.cwd = localPath(ctx.Payload.Cwd)
			}
		}
	}
	var input io.Reader = io.NewSectionReader(f, s.Offset, size-s.Offset)
	if compressed {
		decoder, err := zstd.NewReader(input, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
		if err != nil {
			return old, false, err
		}
		defer decoder.Close()
		input = decoder
	}
	r := bufio.NewReaderSize(input, 64<<10)
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > 32<<20 {
			return old, false, errors.New("日志单行超过限制")
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if compressed && (len(line) > 0 || s.Offset == 0) {
				return old, false, io.ErrUnexpectedEOF
			}
			break
		}
		if err != nil {
			return old, false, err
		}
		s.consume(bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf}))
		s.Offset += int64(len(line))
		line = line[:0]
	}
	current, err := f.Stat()
	if err != nil || current.Size() < size || current.Size() == size && current.ModTime() != info.ModTime() {
		return old, false, errors.New("扫描期间日志变更")
	}
	s.Size = size
	s.Modified = modified
	check = min(size, 4096)
	s.Head = boundary(f, 0, check)
	s.Tail = boundary(f, size-check, check)
	return s, true, nil
}
