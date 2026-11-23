package executable_seq

import (
	"context"
	"fmt"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"maps"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type queryHaveTagMatcher struct{}

func (queryHaveTagMatcher) Match(_ context.Context, q *query_context.Context) (bool, error) {
	return q.HasRequestTag(), nil
}

type requestTagCondition struct {
	root   tagPredicate
	negate bool
}

func (m *requestTagCondition) Match(_ context.Context, q *query_context.Context) (bool, error) {
	return m.root.contains(q.GetRequestTag()) != m.negate, nil
}

type tagPredicate interface{ contains(string) bool }
type tagKeyword string

func (k tagKeyword) contains(s string) bool { return strings.Contains(s, string(k)) }

type tagAll []tagPredicate

func (terms tagAll) contains(s string) bool {
	for _, t := range terms {
		if !t.contains(s) {
			return false
		}
	}
	return true
}

type tagAny []tagPredicate

func (terms tagAny) contains(s string) bool {
	for _, t := range terms {
		if t.contains(s) {
			return true
		}
	}
	return false
}

type tagExpressionParser struct {
	s   string
	pos int
}

func (p *tagExpressionParser) take(token string) bool {
	p.pos = skipTagConditionSpace(p.s, p.pos)
	if strings.HasPrefix(p.s[p.pos:], token) {
		p.pos += len(token)
		return true
	}
	return false
}
func (p *tagExpressionParser) parseOr(depth int) (tagPredicate, error) {
	t, err := p.parseAnd(depth)
	if err != nil {
		return nil, err
	}
	var terms tagAny
	for p.take("||") {
		if terms == nil {
			terms = append(terms, t)
		}
		t, err = p.parseAnd(depth)
		if err != nil {
			return nil, err
		}
		terms = append(terms, t)
	}
	if len(terms) > 0 {
		return terms, nil
	}
	return t, nil
}
func (p *tagExpressionParser) parseAnd(depth int) (tagPredicate, error) {
	t, err := p.parseAtom(depth)
	if err != nil {
		return nil, err
	}
	var terms tagAll
	for p.take("&&") {
		if terms == nil {
			terms = append(terms, t)
		}
		t, err = p.parseAtom(depth)
		if err != nil {
			return nil, err
		}
		terms = append(terms, t)
	}
	if len(terms) > 0 {
		return terms, nil
	}
	return t, nil
}
func (p *tagExpressionParser) parseAtom(depth int) (tagPredicate, error) {
	if p.take("(") {
		if depth >= 256 {
			return nil, fmt.Errorf("parentheses nested more than 256 levels")
		}
		v, err := p.parseOr(depth + 1)
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, fmt.Errorf("expected ')' at byte %d", p.pos)
		}
		return v, nil
	}
	start := p.pos
	off := strings.IndexAny(p.s[start:], "&|()")
	if off < 0 {
		p.pos = len(p.s)
	} else {
		p.pos += off
	}
	s := strings.TrimSpace(p.s[start:p.pos])
	if s == "" {
		return nil, fmt.Errorf("expected a non-empty keyword at byte %d", start)
	}
	return tagKeyword(s), nil
}
func skipTagConditionSpace(s string, i int) int {
	for i < len(s) && strings.ContainsRune(" \t\r\n", rune(s[i])) {
		i++
	}
	return i
}
func requestTagMethodBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
}

func parseRequestTagMethod(s string, start int) (*requestTagCondition, int, error) {
	i := start + len("request.tag.")
	begin := i
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || s[i] == '_') {
		i++
	}
	method := s[begin:i]
	if method != "contain" && method != "notcontain" {
		return nil, 0, fmt.Errorf("unknown request.tag method %q; want contain or notcontain", method)
	}
	i = skipTagConditionSpace(s, i)
	if i == len(s) || s[i] != '(' {
		return nil, 0, fmt.Errorf("request.tag.%s requires a parenthesized string argument", method)
	}
	i = skipTagConditionSpace(s, i+1)
	if i == len(s) || s[i] != '"' {
		return nil, 0, fmt.Errorf("request.tag.%s requires one double-quoted string argument", method)
	}
	startQuote := i
	i++
	for i < len(s) && s[i] != '"' {
		if s[i] == '\\' {
			i++
		}
		i++
	}
	if i >= len(s) {
		return nil, 0, fmt.Errorf("unclosed string argument for request.tag.%s", method)
	}
	literal, err := strconv.Unquote(s[startQuote : i+1])
	if err != nil {
		return nil, 0, fmt.Errorf("invalid request.tag.%s string: %w", method, err)
	}
	i = skipTagConditionSpace(s, i+1)
	if i == len(s) || s[i] != ')' {
		return nil, 0, fmt.Errorf("expected ')' after request.tag.%s string argument", method)
	}
	p := tagExpressionParser{s: literal}
	root, err := p.parseOr(0)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid request.tag.%s expression: %w", method, err)
	}
	if p.pos != len(literal) {
		return nil, 0, fmt.Errorf("unexpected token at byte %d in request.tag.%s expression", p.pos, method)
	}
	return &requestTagCondition{root: root, negate: method == "notcontain"}, i + 1, nil
}

func compileRequestTagConditions(s string, configured map[string]Matcher) (string, map[string]Matcher, error) {
	if !strings.Contains(s, "request.tag.") {
		return s, configured, nil
	}
	all := maps.Clone(configured)
	if all == nil {
		all = make(map[string]Matcher)
	}
	var b strings.Builder
	var quote byte
	n := 0
	for i := 0; i < len(s); {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			i++
			if c == '\\' && i < len(s) {
				b.WriteByte(s[i])
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		}
		if strings.HasPrefix(s[i:], "request.tag.") && requestTagMethodBoundary(s, i) {
			m, end, err := parseRequestTagMethod(s, i)
			if err != nil {
				return "", nil, fmt.Errorf("request tag condition at byte %d: %w", i, err)
			}
			var name string
			for {
				name = fmt.Sprintf("request_tag_condition_%d", n)
				n++
				if _, ok := all[name]; !ok {
					break
				}
			}
			all[name] = m
			b.WriteString("(" + name + ")")
			i = end
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), all, nil
}
