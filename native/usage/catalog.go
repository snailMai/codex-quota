package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Project names and grouping are independent of the signed metering records.
// An entry refers to a device + full signed project id, even for shared repos.
type ProjectEntry struct {
	Name, OS, Method string
	Hidden           bool
}
type Decision struct {
	Group, Writer string
	Clock         uint64
}
type ProjectDoc struct {
	Entries   map[string]ProjectEntry
	Decisions map[string]Decision
}
type catalog struct {
	Space, Owner string
	ProjectDoc
}
type localPrefs struct {
	Hidden    map[string]bool
	Names     map[string]string
	Decisions map[string]Decision
}
type ProjectEdit struct{ Action, ID, Target, Name string }
type ProjectItem struct {
	ID, Name, OS, Method, Group, Display string
	Local, Hidden, Pending, Merged       bool
}
type envelope struct {
	Revision uint64
	Data     []byte
}

var memberID = regexp.MustCompile("^[A-Z2-7]{26}:[a-f0-9]{64}$")
var plainName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N} ._()+-]{0,79}$`)

func allowedName(s string) bool {
	lower := strings.ToLower(s)
	return plainName.MatchString(s) && !strings.Contains(s, "..") && !strings.HasPrefix(lower, "sk-") && !strings.HasPrefix(lower, "ghp_") && !idPattern.MatchString(lower) && s != "未分类" && s != "多项目待确认"
}
func prefs(db *database, c catalog) (localPrefs, error) {
	p := localPrefs{map[string]bool{}, map[string]string{}, map[string]Decision{}}
	err := db.load("catalog-prefs:"+c.Space+":"+c.Owner, &p)
	return p, err
}
func newer(a, b Decision) bool { return a.Clock > b.Clock || a.Clock == b.Clock && a.Writer > b.Writer }
func (c catalog) overlay(p localPrefs) {
	for id, e := range c.Entries {
		if strings.HasPrefix(id, c.Owner+":") {
			if name := p.Names[id]; name != "" {
				e.Name = name
			}
			e.Hidden = p.Hidden[id]
			c.Entries[id] = e
		}
	}
	for id, v := range p.Decisions {
		if newer(v, c.Decisions[id]) {
			c.Decisions[id] = v
		}
	}
}
func (c catalog) group(id string) string {
	if d := c.Decisions[id]; d.Group != "" {
		return d.Group
	}
	return strings.SplitN(id, ":", 2)[1]
}

// A separate key for each device, scoped to the paired account. The filename,
// schema and revision are authenticated as associated data.
func projectCipher(key, owner string) (cipher.AEAD, error) {
	raw, err := hex.DecodeString(sign(key, "projects/v1/"+owner))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func aad(space, owner string, n uint64) []byte {
	b, _ := json.Marshal([]any{"projects/v1", space, owner, n})
	return b
}
func decodeDoc(box envelope, a cipher.AEAD, space, owner string) (ProjectDoc, bool) {
	var doc ProjectDoc
	n := a.NonceSize()
	if box.Revision == 0 || len(box.Data) < n+a.Overhead() {
		return doc, false
	}
	b, err := a.Open(nil, box.Data[:n], box.Data[n:], aad(space, owner, box.Revision))
	if err != nil || json.Unmarshal(b, &doc) != nil {
		return doc, false
	}
	for id, e := range doc.Entries {
		if !memberID.MatchString(id) || !strings.HasPrefix(id, owner+":") || !allowedName(e.Name) || e.Hidden || e.OS != "Windows" && e.OS != "macOS" {
			return doc, false
		}
	}
	for id, d := range doc.Decisions {
		if !memberID.MatchString(id) || !idPattern.MatchString(d.Group) || d.Writer != owner || d.Clock == 0 {
			return doc, false
		}
	}
	return doc, true
}

func exchangeDoc(db *database, dir, key, space, owner string, next *ProjectDoc) (ProjectDoc, bool) {
	var last, box envelope
	var empty ProjectDoc
	a, err := projectCipher(key, owner)
	if err != nil || !devicePattern.MatchString(owner) {
		return empty, false
	}
	path := filepath.Join(dir, owner+".json")
	index := "project-doc:" + space + ":" + owner
	if db.load(index, &last) != nil {
		return empty, false
	}
	prior, valid := decodeDoc(last, a, space, owner)
	if !valid {
		prior = empty
	}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 4<<20 {
			return prior, false
		}
		data, e := os.ReadFile(path)
		if e != nil || json.Unmarshal(data, &box) != nil || box.Revision < last.Revision || box.Revision == last.Revision && !reflect.DeepEqual(box, last) {
			return prior, false
		}
		doc, ok := decodeDoc(box, a, space, owner)
		if !ok {
			return prior, false
		}
		if box.Revision > last.Revision && db.save(index, box) != nil {
			return doc, false
		}
		if next == nil || reflect.DeepEqual(*next, doc) {
			return doc, true
		}
		prior = doc
	} else if !os.IsNotExist(err) {
		return prior, false
	} else if next == nil {
		return prior, last.Revision == 0
	} else {
		box.Revision = last.Revision
	}
	box.Revision++
	nonce := make([]byte, a.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return prior, false
	}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > 2<<20 {
		return prior, false
	}
	box.Data = a.Seal(nonce, nonce, raw, aad(space, owner, box.Revision))
	if writeJSON(path, box) != nil || db.save(index, box) != nil {
		return prior, false
	}
	return *next, true
}

func (c catalog) exchange(db *database, root, key string, write bool) bool {
	dir, err := secureDir(root, "v1", c.Space, "projects")
	p, e := prefs(db, c)
	if err != nil || e != nil {
		return false
	}
	base := c.Entries
	c.Entries = maps.Clone(base)
	c.overlay(p)
	owners := map[string]bool{c.Owner: true}
	own := ProjectDoc{map[string]ProjectEntry{}, p.Decisions}
	for id, item := range c.Entries {
		owner := strings.SplitN(id, ":", 2)[0]
		owners[owner] = true
		if owner == c.Owner && !item.Hidden && allowedName(item.Name) {
			own.Entries[id] = item
		}
	}
	healthy := true
	for owner := range owners {
		var next *ProjectDoc
		if owner == c.Owner && write {
			next = &own
		}
		doc, ok := exchangeDoc(db, dir, key, c.Space, owner, next)
		if !ok {
			healthy = false
		}
		if owner != c.Owner {
			for id, item := range doc.Entries {
				if raw, found := c.Entries[id]; found && raw.OS == item.OS {
					base[id] = item
				}
			}
		}
		for id, d := range doc.Decisions {
			if newer(d, c.Decisions[id]) {
				c.Decisions[id] = d
			}
		}
	}
	return healthy
}

func (c catalog) edit(db *database, edit ProjectEdit) error {
	bad := errors.New("项目或名称无效，请刷新后重试")
	if _, ok := c.Entries[edit.ID]; !ok {
		return bad
	}
	p, err := prefs(db, c)
	if err != nil {
		return bad
	}
	c.overlay(p)
	var clock uint64
	for _, d := range c.Decisions {
		clock = max(clock, d.Clock)
	}
	switch edit.Action {
	case "merge", "split":
		if clock == ^uint64(0) {
			return bad
		}
		target := digest("split:" + edit.ID + ":" + strconv.FormatUint(clock+1, 10))
		if edit.Action == "merge" {
			if _, ok := c.Entries[edit.Target]; !ok || edit.ID == edit.Target {
				return bad
			}
			target = c.group(edit.Target)
		}
		for id := range c.Entries {
			if id == edit.ID || edit.Action == "merge" && c.group(id) == c.group(edit.ID) {
				p.Decisions[id] = Decision{target, c.Owner, clock + 1}
			}
		}
	case "hide", "show", "name":
		if !strings.HasPrefix(edit.ID, c.Owner+":") {
			return bad
		}
		if edit.Action == "name" {
			name := strings.TrimSpace(edit.Name)
			if name != "" && !allowedName(name) {
				return errors.New("请填写不含路径或凭据的项目简称")
			}
			p.Names[edit.ID] = name
		} else {
			p.Hidden[edit.ID] = edit.Action == "hide"
		}
	default:
		return bad
	}
	if db.save("catalog-prefs:"+c.Space+":"+c.Owner, p) != nil {
		return errors.New("项目设置保存失败")
	}
	return nil
}

// Resolve labels only after deduplication. Distinct ids must remain separate
// even when their display names coincide.
func (c catalog) resolve(rows []DeviceEvent) []ProjectItem {
	ids := make([]string, 0, len(c.Entries))
	for id := range c.Entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	counts := map[string]int{}
	labels := map[string]string{}
	byName := map[string]map[string]bool{}
	for _, id := range ids {
		g := c.group(id)
		counts[g]++
		name := c.Entries[id].Name
		if name != "" {
			if labels[g] == "" || strings.HasSuffix(id, ":"+g) {
				labels[g] = name
			}
			n := strings.ToLower(name)
			if byName[n] == nil {
				byName[n] = map[string]bool{}
			}
			byName[n][g] = true
		}
	}
	items := []ProjectItem{}
	used := map[string]string{}
	final := map[string]string{}
	for _, id := range ids {
		e := c.Entries[id]
		g := c.group(id)
		label := labels[g]
		if label == "" {
			label = "项目 " + g[:8]
		}
		pending := len(byName[strings.ToLower(e.Name)]) > 1
		if len(byName[strings.ToLower(label)]) > 1 {
			label += " · " + e.OS + " " + g[:6]
		}
		if final[g] == "" {
			for used[label] != "" && used[label] != g {
				label += " · " + g[:8]
			}
			used[label] = g
			final[g] = label
		}
		items = append(items, ProjectItem{id, e.Name, e.OS, e.Method, g, final[g], strings.HasPrefix(id, c.Owner+":"), e.Hidden, pending, counts[g] > 1})
	}
	for i, r := range rows {
		if r.Member != "" {
			group := c.group(r.Member)
			if labels[group] == "" {
				rows[i].Project = "未分类"
				continue
			}
			rows[i].Project = final[group]
			for _, other := range r.Also {
				if other == "" || c.group(other) != group {
					rows[i].Project = "多项目待确认"
					break
				}
			}
		}
	}
	return items
}

// Keep the most recent paired snapshot in the existing account-scoped cache.
// Unchanged manifests and metadata do not cause a rewrite of the response list.
func saveView(db *database, account, stamp string, view SyncResult) error {
	var last string
	if db.load("view-stamp:"+account, &last) == nil && last == stamp {
		return nil
	}
	if _, err := db.query("BEGIN IMMEDIATE", nil); err != nil {
		return err
	}
	defer db.query("ROLLBACK", nil)
	if err := db.save("latest-project-view:"+account, view); err != nil {
		return err
	}
	if err := db.save("view-stamp:"+account, stamp); err != nil {
		return err
	}
	_, err := db.query("COMMIT", nil)
	return err
}
