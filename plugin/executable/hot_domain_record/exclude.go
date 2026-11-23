package hot_domain_record

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
)

type domainExclusions struct{ exact, suffixes map[string]bool }

func compileDomainExclusions(rules []string) (*domainExclusions, error) {
	e := &domainExclusions{map[string]bool{}, map[string]bool{}}
	for i, rule := range rules {
		s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rule)), ".")
		wild := strings.HasPrefix(s, "*.")
		if wild {
			s = s[2:]
		}
		if !validDomainName(s) {
			return nil, fmt.Errorf("exclude[%d]: %q must be a domain name or *.domain suffix rule", i, rule)
		}
		if wild {
			e.suffixes[s] = true
		} else {
			e.exact[s] = true
		}
	}
	return e, nil
}
func (e *domainExclusions) matches(name string) bool {
	if e.exact[name] {
		return true
	}
	for {
		if e.suffixes[name] {
			return true
		}
		_, rest, ok := strings.Cut(name, ".")
		if !ok {
			return false
		}
		name = rest
	}
}
func (e *domainExclusions) fingerprint() string {
	var rules []string
	for k := range e.exact {
		rules = append(rules, k)
	}
	for k := range e.suffixes {
		rules = append(rules, "*."+k)
	}
	sort.Strings(rules)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(rules, "\n"))))
}
