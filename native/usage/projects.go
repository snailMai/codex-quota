package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Only local hashes and display names survive a scan. Never run a logged command.
type ProjectHint struct {
	Root, Name, Repo string
	Multiple         bool
}

var workDirArg = regexp.MustCompile("(?i)(?:^|[,{\\s])['\"]?workdir['\"]?\\s*:\\s*[\"'\x60]([^\"'\x60\\r\\n]+)[\"'\x60]")
var changeDir = regexp.MustCompile("(?i)(?:^|[;\"'\x60\\n])\\s*(?:cd|git -C|Set-Location(?:\\s+-(?:Literal)?Path)?)\\s+(?:\"([^\"]+)\"|'([^']+)'|([^;\"'\\s&|\x60]+))")
var patchFile = regexp.MustCompile("(?m)^\\*\\*\\* (?:Update|Add|Delete) File: ([^\\r\\n]+)")
var github = regexp.MustCompile("(?i)^(?:https://github\\.com/|git@github\\.com:|ssh://git@github\\.com/)([a-z0-9_.-]+/[a-z0-9_.-]+?)(?:\\.git)?/?$")

func repositoryID(root string) string {
	// Limit automatic cross-device merging to an unambiguous public host namespace.
	config := filepath.Join(root, ".git", "config")
	if info, err := os.Lstat(config); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return ""
	}
	b, err := os.ReadFile(config)
	if err != nil {
		return ""
	}
	origin := false
	id := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			origin = line == "[remote \"origin\"]"
			continue
		}
		if !origin {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "url") {
			continue
		}
		m := github.FindStringSubmatch(strings.TrimSpace(v))
		if m == nil || id != "" {
			return ""
		}
		id = digest("github.com/" + strings.ToLower(m[1]))
	}
	return id
}

func windowsDrive(path string) string {
	if strings.HasPrefix(path, "\\\\?\\") && len(path) >= 7 && path[5] == ':' && path[6] == '\\' && (path[4] >= 'a' && path[4] <= 'z' || path[4] >= 'A' && path[4] <= 'Z') {
		return path[4:]
	}
	return path
}

func localPath(path string) string {
	if runtime.GOOS == "windows" {
		path = windowsDrive(path)
	}
	if !filepath.IsAbs(path) || strings.HasPrefix(path, "//") || strings.HasPrefix(path, "\\\\") {
		return ""
	}
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func marker(dir string) bool {
	for _, m := range []string{"AGENTS.md", "go.mod", "package.json", "pyproject.toml", "Cargo.toml"} {
		if info, err := os.Lstat(filepath.Join(dir, m)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func (s *State) hint(path string) {
	base := s.cwd
	if runtime.GOOS == "windows" {
		path = windowsDrive(path)
	}
	if base == "" || s.Turn == "" || s.Thread == "" || len(path) > 4096 || strings.ContainsAny(path, "$\x00\r\n*?") {
		return
	}
	if path == "" || strings.HasPrefix(path, "\\") || strings.HasPrefix(path, "//") {
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	path = localPath(path)
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) > 32 {
		return
	}
	dir := base
	var hint ProjectHint
	for _, part := range parts {
		if strings.HasPrefix(part, ".") || part == "node_modules" || part == "vendor" {
			break
		}
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			break
		}
		if git, e := os.Lstat(filepath.Join(dir, ".git")); e == nil && (git.IsDir() || git.Mode().IsRegular()) {
			hint = ProjectHint{Root: digest(dir), Name: part, Repo: repositoryID(dir)}
			break
		}
		if hint.Root == "" && marker(dir) {
			hint = ProjectHint{Root: digest(dir), Name: part}
		}
	}
	if hint.Root == "" {
		return
	}
	if s.Hints == nil {
		s.Hints = map[string]ProjectHint{}
	}
	k := s.Thread + s.Turn
	prev := s.Hints[k]
	if prev.Multiple || prev.Root != "" && prev.Root != hint.Root {
		hint = ProjectHint{Multiple: true}
	}
	s.Hints[k] = hint
}

func (s *State) tool(payload []byte) {
	if s.Context.Project != "未分类" || s.Turn == "" {
		return
	}
	var call struct{ Type, Name, Input, Arguments string }
	if json.Unmarshal(payload, &call) != nil || call.Type != "custom_tool_call" && call.Type != "function_call" {
		return
	}
	var text string
	switch call.Name {
	case "shell":
		var args struct{ Workdir string }
		if json.Unmarshal([]byte(call.Arguments), &args) == nil {
			s.hint(args.Workdir)
		}
		return
	case "exec_command", "shell_command":
		var args struct{ Workdir, Cmd, Command string }
		if json.Unmarshal([]byte(call.Arguments), &args) != nil {
			return
		}
		s.hint(args.Workdir)
		text = args.Cmd + "\n" + args.Command
	case "apply_patch":
		text = call.Input
	case "exec":
		text = call.Input
		if !strings.Contains(text, "exec_command") && !strings.Contains(text, "apply_patch") {
			return
		}
		for _, m := range workDirArg.FindAllStringSubmatch(text, 64) {
			s.hint(strings.ReplaceAll(m[1], "\\\\", "\\"))
		}
	default:
		return
	}
	for _, pattern := range []*regexp.Regexp{changeDir, patchFile} {
		for _, m := range pattern.FindAllStringSubmatch(text, 64) {
			s.hint(strings.ReplaceAll(strings.Join(m[1:], ""), "\\\\", "\\"))
		}
	}
}

func aliasFile() (map[string]string, error) {
	dir, err := usageDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "aliases.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var mappings map[string]string
	err = json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &mappings)
	return mappings, err
}

func turnRule(r Local) string { return "turn:" + digest(r.Account+r.Thread+r.Turn) }

func sessionRule(r Local) string { return "session:" + digest(r.Account+r.Thread) }

func assign(r Local, rules map[string]string) (Local, string) {
	if name := strings.TrimSpace(rules[turnRule(r)]); name != "" {
		r.Project = name
		return r, "手动回合"
	}
	if name := strings.TrimSpace(rules[sessionRule(r)]); name != "" {
		r.Project = name
		return r, "手动会话"
	}
	if r.Root != "" && strings.TrimSpace(rules[r.Root]) != "" {
		r.Project = strings.TrimSpace(rules[r.Root])
		return r, "手动目录"
	}
	if r.Project != "未分类" && r.Project != "" {
		return r, "Git 工作区"
	}
	if r.Hint.Multiple {
		r.Project = "多项目待确认"
		return r, "多项目待确认"
	}
	if r.Hint.Root != "" {
		r.Root, r.Project, r.Repo = r.Hint.Root, r.Hint.Name, r.Hint.Repo
		if name := strings.TrimSpace(rules[r.Root]); name != "" {
			r.Project = name
			return r, "手动目录"
		}
		return r, "工具路径推断"
	}
	r.Project = "未分类"
	return r, "未分类"
}
