package coremain

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// Check the original input before AllSettings drops empty maps and nulls or
// weak decoding turns numbers into strings and strings into booleans.
func checkProxyInput(v *viper.Viper) error {
	panel, _ := v.Get("console").(map[string]any)
	if err := checkProxyFields("console", panel); err != nil {
		return err
	}
	// The existing decoder also accepts a single mapping in place of a list.
	items := func(value any) []any {
		if list, ok := value.([]any); ok {
			return list
		}
		if _, ok := value.(map[string]any); ok {
			return []any{value}
		}
		return nil
	}
	for i, raw := range items(v.Get("servers")) {
		server, _ := raw.(map[string]any)
		for j, rawListener := range items(server["listeners"]) {
			listener, _ := rawListener.(map[string]any)
			if err := checkProxyFields(fmt.Sprintf("servers[%d].listeners[%d]", i, j), listener); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkProxyFields(prefix string, listener map[string]any) error {
	value, present := listener["reverse_proxy"]
	if present || prefix == "console" {
		if raw, ok := listener["uds"]; ok {
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("%s.uds must be a boolean", prefix)
			}
		}
	}
	if !present {
		return nil
	}
	path := prefix + ".reverse_proxy"
	proxy, ok := value.(map[string]any)
	if !ok || len(proxy) == 0 {
		return fmt.Errorf("%s must be a non-empty mapping", path)
	}
	for field, raw := range proxy {
		switch field {
		case "trusted_proxies":
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("%s.trusted_proxies must be a non-empty list", path)
			}
			for i, entry := range list {
				if addr, ok := entry.(string); !ok || strings.TrimSpace(addr) == "" {
					return fmt.Errorf("%s.trusted_proxies[%d] must be a non-empty string", path, i)
				}
			}
		case "trust_unix_socket":
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("%s.trust_unix_socket must be a boolean", path)
			}
		case "client_protocol_header":
			if name, ok := raw.(string); !ok || strings.TrimSpace(name) == "" {
				return fmt.Errorf("%s.client_protocol_header must be a non-empty string", path)
			}
		default:
			return fmt.Errorf("%s: unknown field %q", path, field)
		}
	}
	if raw, ok := listener["get_user_ip_from_header"]; ok {
		if name, ok := raw.(string); !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("%s.get_user_ip_from_header must be a non-empty string", prefix)
		}
	}
	return nil
}

func proxyPort(addr string) (uint16, error) {
	if strings.HasPrefix(addr, ":") {
		addr = "0.0.0.0" + addr
	}
	a, err := netip.ParseAddrPort(addr)
	if err != nil || a.Port() == 0 {
		return 0, errors.New("expected a proxy listen IP and port")
	}
	ip := a.Addr().Unmap()
	if !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsUnspecified() {
		return 0, errors.New("proxy must listen on a loopback, private or wildcard address")
	}
	return a.Port(), nil
}

// A legacy UDS listener unlinks its path before binding. Check all paths in
// the merged configuration, including aliases through a symlinked directory.
type socketPaths map[string]string

func (paths socketPaths) add(field, addr string, proxy bool) error {
	if proxy && (!filepath.IsAbs(addr) || filepath.Clean(addr) != addr || strings.ContainsRune(addr, 0)) {
		return fmt.Errorf("%s must be an absolute filesystem socket path", field)
	}
	if strings.HasPrefix(addr, "@") {
		return nil
	}
	dir, name := filepath.Split(addr)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	key, err := filepath.Abs(filepath.Join(dir, name))
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if prev := paths[key]; prev != "" {
		return fmt.Errorf("%s must use a different socket from %s", field, prev)
	}
	paths[key] = field
	return nil
}
