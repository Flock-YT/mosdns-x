// Package runtimehistory stores the DNS process's sanitized operational events.
// It does not depend on the web console or the DNS statistics database.
package runtimehistory

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Settings struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retentionDays"`
	MaxSizeMiB    int  `json:"maxSizeMiB"`
}

var defaults = Settings{true, 7, 64}

var (
	ErrInvalid     = errors.New("运行日志保留期应为 1 到 3650 天，容量应为 1 到 65536 MiB")
	ErrConflict    = errors.New("settings.yaml 已被修改，请重新载入后再保存")
	ErrConfirm     = errors.New("缩短期限或减小容量会删除较早的运行历史，请确认后再保存")
	ErrConfig      = errors.New("无法安全读取或修改 settings.yaml，请检查格式、链接和权限")
	ErrWrite       = errors.New("无法保存 settings.yaml，请检查文件及运行目录的写权限和剩余空间")
	ErrUnavailable = errors.New("运行日志库不可用，请检查运行目录和 settings.yaml 后重启")
)

func (p Settings) valid() bool {
	return p.RetentionDays >= 1 && p.RetentionDays <= 3650 && p.MaxSizeMiB >= 1 && p.MaxSizeMiB <= 65536
}
func (p Settings) bytes() int64 { return int64(p.MaxSizeMiB) << 20 }

type document struct {
	data     []byte
	info     os.FileInfo
	version  string
	settings Settings
	section  *yaml.Node
}

func readDocument(path string) (document, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return document{version: "new", settings: defaults}, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return document{}, ErrConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return document{}, ErrConfig
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(fi, opened) {
		return document{}, ErrConfig
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || int64(len(data)) != fi.Size() {
		return document{}, ErrConfig
	}
	d, err := parseDocument(data)
	if err != nil {
		return document{}, err
	}
	d.info = fi
	return d, nil
}

func parseDocument(data []byte) (document, error) {
	d := document{data: data, settings: defaults, version: fmt.Sprintf("%x", sha256.Sum256(data))}
	reader := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if len(data) > 1<<20 || reader.Decode(&root) != nil || reader.Decode(&yaml.Node{}) != io.EOF ||
		len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return document{}, ErrConfig
	}
	var values map[string]any
	// Decode once to reject duplicate keys and invalid aliases before inspecting positions.
	if root.Decode(&values) != nil {
		return document{}, ErrConfig
	}
	for i, k := range root.Content[0].Content {
		if i%2 == 1 {
			continue
		}
		if k.Tag == "!!merge" {
			return document{}, ErrConfig
		}
		if k.Value == "runtime_logs" {
			d.section = root.Content[0].Content[i+1]
		}
	}
	if d.section == nil {
		return d, nil
	}
	if d.section.Kind != yaml.MappingNode || d.section.Anchor != "" {
		return document{}, ErrConfig
	}
	for i, k := range d.section.Content {
		if i%2 == 1 {
			continue
		}
		v := d.section.Content[i+1]
		if k.Tag == "!!merge" || v.Anchor != "" || v.Kind != yaml.ScalarNode {
			return document{}, ErrConfig
		}
		switch k.Value {
		case "enabled":
			if v.Tag != "!!bool" || v.Decode(&d.settings.Enabled) != nil {
				return document{}, ErrConfig
			}
		case "retention_days":
			if v.Tag != "!!int" || v.Decode(&d.settings.RetentionDays) != nil {
				return document{}, ErrConfig
			}
		case "max_size_mib":
			if v.Tag != "!!int" || v.Decode(&d.settings.MaxSizeMiB) != nil {
				return document{}, ErrConfig
			}
		default:
			return document{}, ErrConfig
		}
	}
	if !d.settings.valid() {
		return document{}, ErrInvalid
	}
	return d, nil
}

// Replace plain scalars in place. Re-encoding the whole YAML tree would rewrite
// unrelated keys, comments, quoting and line endings in a hand-maintained file.
func (d document) patch(p Settings) (document, error) {
	lines := strings.SplitAfter(string(d.data), "\n")
	eol := "\n"
	if bytes.Contains(d.data, []byte("\r\n")) {
		eol = "\r\n"
	}
	keys := []string{"enabled", "retention_days", "max_size_mib"}
	missing := map[string]string{
		"enabled": strconv.FormatBool(p.Enabled), "retention_days": strconv.Itoa(p.RetentionDays), "max_size_mib": strconv.Itoa(p.MaxSizeMiB),
	}
	if d.section != nil {
		// Preserve the spelling of unmodified scalars (and omitted defaults).
		if p.Enabled == d.settings.Enabled {
			delete(missing, "enabled")
		}
		if p.RetentionDays == d.settings.RetentionDays {
			delete(missing, "retention_days")
		}
		if p.MaxSizeMiB == d.settings.MaxSizeMiB {
			delete(missing, "max_size_mib")
		}
	}
	indent := 2
	insert := len(lines)
	if n := d.section; n != nil {
		if len(n.Content) == 0 {
			return document{}, ErrConfig
		}
		indent = n.Content[0].Column - 1
		insert = n.Content[len(n.Content)-1].Line
		// YAML also recognizes line separators other than LF. Refuse to
		// change a document whose source offsets we cannot safely map.
		if insert > len(lines) || insert < 1 || indent < 1 {
			return document{}, ErrConfig
		}
		// Right to left also handles explicitly supplied keys in flow maps.
		for j := len(n.Content) - 2; j >= 0; j -= 2 {
			k, v := n.Content[j], n.Content[j+1]
			if _, ok := missing[k.Value]; !ok {
				continue
			}
			if v.Style != 0 || v.Line != k.Line || v.Line > len(lines) {
				return document{}, ErrConfig
			}
			line := []rune(lines[v.Line-1])
			pos := v.Column - 1
			end := pos + len([]rune(v.Value))
			if pos < 0 || end > len(line) || string(line[pos:end]) != v.Value {
				return document{}, ErrConfig
			}
			lines[v.Line-1] = string(line[:pos]) + missing[k.Value] + string(line[end:])
			delete(missing, k.Value)
		}
		if n.Style&yaml.FlowStyle != 0 && len(missing) > 0 {
			return document{}, ErrConfig
		}
	}
	before := strings.Join(lines[:insert], "")
	if len(missing) > 0 {
		if before != "" && !strings.HasSuffix(before, "\n") {
			before += eol
		}
		if d.section == nil {
			before += "runtime_logs:" + eol
		}
		for _, k := range keys {
			if v, ok := missing[k]; ok {
				before += strings.Repeat(" ", indent) + k + ": " + v + eol
			}
		}
	}
	next, err := parseDocument([]byte(before + strings.Join(lines[insert:], "")))
	if err != nil || next.settings != p {
		return document{}, ErrConfig
	}
	return next, nil
}

// Check obvious read-only mounts and mode bits without modifying the
// filesystem on a GET. The actual write still handles ACLs and disk errors.
func (d document) readOnly(path string) bool {
	dir := filepath.Dir(path)
	fi, err := os.Stat(dir)
	return err != nil || fi.Mode().Perm()&0222 == 0 || !writable(dir) ||
		d.info != nil && (d.info.Mode().Perm()&0222 == 0 || !writable(path))
}

// An error after the rename is reported separately from a rejected write: the
// running process must apply the new values once the file has been replaced.
func (d document) replace(path string, next document) (warning string, err error) {
	dir := filepath.Dir(path)
	if d.readOnly(path) {
		return "", ErrWrite
	}
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return "", ErrWrite
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if d.info != nil {
		if preserveOwner(f, path, d.info) != nil || f.Chmod(d.info.Mode().Perm()) != nil {
			return "", ErrWrite
		}
	}
	if _, err = f.Write(next.data); err != nil {
		return "", ErrWrite
	}
	if f.Sync() != nil || f.Close() != nil {
		return "", ErrWrite
	}
	cur, err := readDocument(path)
	if err != nil || cur.version != d.version ||
		d.info != nil && (!os.SameFile(cur.info, d.info) || cur.info.Mode() != d.info.Mode()) {
		return "", ErrConflict
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return "", ErrWrite
	}
	if syncDirectory(dir) != nil {
		return "设置已替换并生效，但无法确认目录已同步到磁盘。", nil
	}
	return "", nil
}
