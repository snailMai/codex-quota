package main

import (
	"crypto/hmac"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// 先发布完整日分片，再发布设备清单。对端即使乱序到达也能发现缺口。
type Manifest struct {
	Schema        int
	Space, Device string
	Updated       int64
	Days          map[string]string
	Signature     string
}

func (m Manifest) signature(key string) string {
	m.Signature = ""
	raw, _ := json.Marshal(m)
	return sign(key, string(raw))
}
func readManifest(path, key, space, device string) (Manifest, error) {
	return readIndex(path, key, space, device, false)
}
func readIndex(path, key, space, device string, allowEmpty bool) (Manifest, error) {
	var m Manifest
	st, err := os.Lstat(path)
	if err != nil {
		return m, err
	}
	if !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return m, errors.New("设备清单异常")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if json.Unmarshal(raw, &m) != nil || m.Schema != 1 || m.Space != space || m.Device != device || (!allowEmpty && len(m.Days) == 0) || !hmac.Equal([]byte(m.Signature), []byte(m.signature(key))) {
		return m, errors.New("设备清单校验失败")
	}
	for day, sig := range m.Days {
		if _, err := time.Parse("2006-01-02", day); err != nil || !idPattern.MatchString(sig) {
			return m, errors.New("日期分片索引无效")
		}
	}
	return m, nil
}
func publishManifest(dir, key, space, device string, days map[string]string) error {
	if len(days) == 0 {
		return nil
	}
	path := filepath.Join(dir, device, "device.json")
	prev, err := readManifest(path, key, space, device)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		unchanged := len(days) == len(prev.Days)
		for day, sig := range prev.Days {
			if days[day] == "" {
				return errors.New("本地缺少历史日期")
			}
			if days[day] != sig {
				unchanged = false
			}
		}
		if unchanged {
			return nil
		}
	}
	m := Manifest{Schema: 1, Space: space, Device: device, Updated: time.Now().UnixMilli(), Days: days}
	m.Signature = m.signature(key)
	return writeJSON(path, m)
}
