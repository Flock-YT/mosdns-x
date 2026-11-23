package config_expand

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ExpandConfig expands parameters from the top-level param mapping.
func ExpandConfig(config map[string]any) (map[string]any, error) {
	params := map[string]string{}
	var paramKey string
	for k, raw := range config {
		if !strings.EqualFold(k, "param") {
			continue
		}
		if paramKey != "" {
			return nil, fmt.Errorf("multiple keys match %q", "param")
		}
		paramKey = k
		switch m := raw.(type) {
		case map[string]string:
			params = maps.Clone(m)
		case map[string]any:
			for _, name := range slices.Sorted(maps.Keys(m)) {
				value, ok := m[name].(string)
				if !ok {
					return nil, fmt.Errorf("param: %s: expected a string expression, got %T", name, m[name])
				}
				params[name] = value
			}
		default:
			return nil, fmt.Errorf("param: expected a mapping, got %T", raw)
		}
	}
	out, err := Expand(config, params)
	delete(out, paramKey)
	return out, err
}

type expander map[string][]string

func Expand(config map[string]any, params map[string]string) (map[string]any, error) {
	e := expander{}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if err := validateParameterName(name); err != nil {
			return nil, fmt.Errorf("param %q: %w", name, err)
		}
		key := strings.ToLower(name)
		if _, ok := e[key]; ok {
			return nil, fmt.Errorf("param names differ only by case: %q", name)
		}
		values, err := expandExpression(params[name])
		if err != nil {
			return nil, fmt.Errorf("param %q: %w", name, err)
		}
		e[key] = values
	}
	out := maps.Clone(config)
	for _, section := range []string{"data_providers", "plugins"} {
		raw, ok := out[section]
		if !ok {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected a list, got %T", section, raw)
		}
		result := make([]any, 0, len(list))
		for i, item := range list {
			path := fmt.Sprintf("%s[%d]", section, i)
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s: expected a mapping, got %T", path, item)
			}
			typ, _ := m["type"].(string)
			switch {
			case section == "data_providers" || typ == "query_matcher":
				values, err := e.expandBlock(m, false, path)
				if err != nil {
					return nil, err
				}
				result = append(result, values...)
			case typ == "sequence" && m["args"] != nil:
				args, ok := m["args"].(map[string]any)
				if !ok {
					return nil, fmt.Errorf("%s.args: expected a mapping, got %T", path, m["args"])
				}
				if exec, exists := args["exec"]; exists {
					expanded, err := e.sequence(exec, path+".args.exec")
					if err != nil {
						return nil, err
					}
					args = maps.Clone(args)
					args["exec"] = expanded
					m = maps.Clone(m)
					m["args"] = args
				}
				result = append(result, m)
			default:
				result = append(result, m)
			}
		}
		seen := map[string]int{}
		for i, item := range result {
			m := item.(map[string]any)
			tag, _ := m["tag"].(string)
			if tag == "" {
				continue
			}
			if first, exists := seen[tag]; exists {
				return nil, fmt.Errorf("%s[%d].tag: duplicate tag %q (first used at %s[%d])", section, i, tag, section, first)
			}
			seen[tag] = i
			if section == "plugins" && m["type"] == "query_matcher" && tag == "query_have_tag" {
				return nil, fmt.Errorf("plugins[%d].tag: %q is reserved for the built-in query matcher", i, tag)
			}
		}
		out[section] = result
	}
	return out, nil
}

func validateParameterName(name string) error {
	if name == "" {
		return fmt.Errorf("parameter name is empty")
	}
	for i, c := range name {
		if c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return fmt.Errorf("invalid parameter name %q", name)
	}
	return nil
}

func expandExpression(s string) ([]string, error) {
	if s == "" {
		return nil, fmt.Errorf("expression is empty")
	}
	values := []string{""}
	for i := 0; i < len(s); {
		end := strings.IndexAny(s[i:], "()|")
		if end < 0 {
			end = len(s) - i
		}
		if end > 0 {
			for k := range values {
				values[k] += s[i : i+end]
			}
			i += end
			continue
		}
		switch s[i] {
		case ')':
			return nil, fmt.Errorf("unexpected ')' at byte %d", i)
		case '|':
			return nil, fmt.Errorf("unexpected '|' outside a choice group at byte %d", i)
		}
		off := strings.IndexAny(s[i+1:], "()")
		if off < 0 {
			return nil, fmt.Errorf("unclosed choice group at byte %d", i)
		}
		j := i + 1 + off
		if s[j] == '(' {
			return nil, fmt.Errorf("nested choice group at byte %d", j)
		}
		alts := strings.Split(s[i+1:j], "|")
		if len(alts) < 2 {
			return nil, fmt.Errorf("choice group at byte %d must contain at least two alternatives", i)
		}
		if slices.Contains(alts, "") {
			return nil, fmt.Errorf("choice group at byte %d contains an empty alternative", i)
		}
		if len(values) > int(^uint(0)>>1)/len(alts) {
			return nil, fmt.Errorf("expression expansion is too large")
		}
		next := make([]string, 0, len(values)*len(alts))
		for _, v := range values {
			for _, a := range alts {
				next = append(next, v+a)
			}
		}
		values = next
		i = j + 1
	}
	return values, nil
}

func orderedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for _, k := range []string{"tag", "type", "file", "auto_reload", "if", "exec", "else_exec", "args"} {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// walk transforms string values. Nested if blocks introduce their own bindings.
func walk(value any, skipNested, root bool, replace func(string) (string, error)) (any, error) {
	switch v := value.(type) {
	case string:
		return replace(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			result, err := walk(item, skipNested, false, replace)
			if err != nil {
				return nil, err
			}
			out[i] = result
		}
		return out, nil
	case map[string]any:
		if _, ok := v["if"]; ok && skipNested && !root {
			return v, nil
		}
		out := make(map[string]any, len(v))
		for _, k := range orderedKeys(v) {
			result, err := walk(v[k], skipNested, false, replace)
			if err != nil {
				return nil, err
			}
			out[k] = result
		}
		return out, nil
	default:
		return v, nil
	}
}

func placeholders(s string, replace func(string) (string, error)) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		off := strings.Index(s[i:], "$"+"{")
		if off < 0 {
			b.WriteString(s[i:])
			break
		}
		start := i + off
		b.WriteString(s[i:start])
		off = strings.IndexByte(s[start+2:], '}')
		if off < 0 {
			return "", fmt.Errorf("unterminated placeholder at byte %d", start)
		}
		end := start + 2 + off
		name := s[start+2 : end]
		if err := validateParameterName(name); err != nil {
			return "", fmt.Errorf("invalid placeholder at byte %d: %w", start, err)
		}
		value, err := replace(name)
		if err != nil {
			return "", err
		}
		b.WriteString(value)
		i = end + 1
	}
	return b.String(), nil
}

func (e expander) expandBlock(m map[string]any, nested bool, path string) ([]any, error) {
	var names []string
	_, err := walk(m, nested, true, func(s string) (string, error) {
		return placeholders(s, func(name string) (string, error) {
			key := strings.ToLower(name)
			if _, ok := e[key]; !ok {
				return "", fmt.Errorf("undefined param %q", name)
			}
			if !slices.Contains(names, key) {
				names = append(names, key)
			}
			return "", nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	bindings := []map[string]string{{}}
	for _, key := range names {
		vals := e[key]
		if len(bindings) > int(^uint(0)>>1)/len(vals) {
			return nil, fmt.Errorf("%s: parameter expansion is too large", path)
		}
		var next []map[string]string
		for _, b := range bindings {
			for _, v := range vals {
				n := maps.Clone(b)
				n[key] = v
				next = append(next, n)
			}
		}
		bindings = next
	}
	out := make([]any, 0, len(bindings))
	for _, b := range bindings {
		replaced, err := walk(m, nested, true, func(s string) (string, error) {
			return placeholders(s, func(name string) (string, error) { return b[strings.ToLower(name)], nil })
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if nested {
			block := replaced.(map[string]any)
			for _, k := range orderedKeys(block) {
				block[k], err = e.sequence(block[k], path+"."+k)
				if err != nil {
					return nil, err
				}
			}
		}
		out = append(out, replaced)
	}
	return out, nil
}

func (e expander) sequence(value any, path string) (any, error) {
	switch v := value.(type) {
	case []any:
		out := make([]any, 0, len(v))
		for i, item := range v {
			sub := fmt.Sprintf("%s[%d]", path, i)
			if m, ok := item.(map[string]any); ok {
				if _, ok := m["if"]; ok {
					blocks, err := e.expandBlock(m, true, sub)
					if err != nil {
						return nil, err
					}
					out = append(out, blocks...)
					continue
				}
			}
			x, err := e.sequence(item, sub)
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	case map[string]any:
		if _, ok := v["if"]; ok {
			blocks, err := e.expandBlock(v, true, path)
			if err != nil {
				return nil, err
			}
			if len(blocks) == 1 {
				return blocks[0], nil
			}
			return blocks, nil
		}
		m := maps.Clone(v)
		for _, k := range orderedKeys(v) {
			x, err := e.sequence(v[k], path+"."+k)
			if err != nil {
				return nil, err
			}
			m[k] = x
		}
		return m, nil
	default:
		return v, nil
	}
}
