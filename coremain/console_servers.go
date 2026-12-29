package coremain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pmkol/mosdns-x/pkg/console"
)

// The configured protocol determines authorization. Never infer it from a
// missing user ID, the negotiated HTTP version or the transport alone.
func (l *ServerListenerConfig) protocolName() string {
	switch l.Protocol {
	case "", "udp":
		return "UDP"
	case "tcp":
		return "TCP"
	case "dot", "tls":
		return "DoT"
	case "quic", "doq":
		return "DoQ"
	case "https", "doh":
		return "DoH"
	case "doh3", "h3":
		return "DoH3"
	case "http":
		return "HTTP"
	}
	return ""
}

func (l *ServerListenerConfig) isDoH() bool {
	switch l.protocolName() {
	case "DoH", "DoH3", "HTTP":
		return true
	}
	return false
}

func (l *ServerListenerConfig) bindingKey() (string, error) {
	addr := l.Addr
	if l.UnixDomainSocket {
		if !strings.HasPrefix(addr, "@") {
			var err error
			addr, err = socketPath(addr)
			if err != nil {
				return "", err
			}
		}
	} else {
		host, service, err := net.SplitHostPort(addr)
		if err != nil {
			return "", err
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			host = ip.Unmap().String()
		} else {
			host = strings.ToLower(host)
		}
		port, err := net.LookupPort(l.consoleNetwork(), service)
		if err != nil {
			return "", err
		}
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return l.protocolName() + "/" + l.consoleNetwork() + "/" + addr, nil
}

func socketPath(addr string) (string, error) {
	dir, name := filepath.Split(addr)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Abs(filepath.Join(dir, name))
}

// Compute once after include expansion. The display order, the selected
// pipeline and human-readable labels never enter the persistent identifier.
func consoleServers(configs []ServerConfig) ([]console.Server, error) {
	servers := make([]console.Server, len(configs))
	seen := make(map[string]int)
	counts := make(map[string]int)
	for i, cfg := range configs {
		s := &servers[i]
		s.Name = strings.TrimSpace(cfg.Name)
		if s.Name == "" {
			s.Name = cfg.Exec
		}
		counts[s.Name]++
		keys := make([]string, 0, len(cfg.Listeners))
		for j, l := range cfg.Listeners {
			key, err := l.bindingKey()
			if err != nil {
				return nil, fmt.Errorf("servers[%d].listeners[%d]: %w", i, j, err)
			}
			keys = append(keys, key)
			s.HasDoH = s.HasDoH || l.isDoH()
		}
		slices.Sort(keys)
		hash := sha256.Sum256([]byte(strings.Join(slices.Compact(keys), "\x00")))
		s.ID = hex.EncodeToString(hash[:16])
		if prev, ok := seen[s.ID]; ok {
			return nil, fmt.Errorf("servers[%d] and servers[%d] have identical listener sets", prev, i)
		}
		seen[s.ID] = i
	}

	// Reserve literal names (including names that already end in a suffix).
	numbers := make(map[string]int)
	for i, s := range servers {
		if counts[s.Name] == 1 && s.Name != "总数据" {
			continue
		}
		for {
			numbers[s.Name]++
			label := fmt.Sprintf("%s (%d)", s.Name, numbers[s.Name])
			if counts[label] == 0 {
				servers[i].Name = label
				break
			}
		}
	}
	return servers, nil
}
