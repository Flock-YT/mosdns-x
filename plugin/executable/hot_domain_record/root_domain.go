package hot_domain_record

import (
	"github.com/miekg/dns"
	"golang.org/x/net/publicsuffix"
	"strings"
	"unicode"
)

func validDomainName(name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\:*?[]") || strings.IndexFunc(name, unicode.IsSpace) >= 0 {
		return false
	}
	_, ok := dns.IsDomainName(name + ".")
	return ok
}
func rootDomainName(name string) (string, bool) {
	if !validDomainName(name) {
		return "", false
	}
	r, err := publicsuffix.EffectiveTLDPlusOne(name)
	return r, err == nil
}
