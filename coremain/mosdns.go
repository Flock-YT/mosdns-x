/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package coremain

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/pprof"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/mlog"
	"github.com/pmkol/mosdns-x/pkg/console"
	"github.com/pmkol/mosdns-x/pkg/data_provider"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/pmkol/mosdns-x/pkg/runtimehistory"
	"github.com/pmkol/mosdns-x/pkg/safe_close"
)

type Mosdns struct {
	dnsOnly     bool
	tokenAuth   bool
	history     *runtimehistory.Store
	pluginState *pluginstate.Store
	console     *console.Console
	consolePath string
	logger      *zap.Logger

	// Data
	dataManager *data_provider.DataManager

	// Plugins
	execs    map[string]executable_seq.Executable
	matchers map[string]executable_seq.Matcher

	httpAPIMux    *http.ServeMux
	httpAPIServer *http.Server

	metricsReg *prometheus.Registry

	plugins     []Plugin
	queryMu     sync.Mutex
	queryClosed bool
	queryWG     sync.WaitGroup
	sc          *safe_close.SafeClose
}

func RunMosdns(cfg *Config) error {
	if cfg.StateDir == "" {
		cfg.StateDir = "runtime-data"
	}
	return runMosdns(context.Background(), cfg)
}

func runMosdns(ctx context.Context, cfg *Config) (retErr error) {
	base, err := validateConsole(cfg)
	if err != nil {
		return err
	}
	for i, p := range cfg.Plugins {
		if p.Type == "query_matcher" && p.Tag == "query_have_tag" {
			return fmt.Errorf("plugin #%d tag %q is reserved for the built-in query matcher", i, p.Tag)
		}
	}
	lg, closeLogger, err := mlog.NewLoggerWithClose(&cfg.Log)
	if err != nil {
		return fmt.Errorf("failed to init logger: %w", err)
	}

	defer func() { retErr = errors.Join(retErr, closeLogger()) }()
	history := runtimehistory.Open(cfg.StateDir)
	defer func() { retErr = errors.Join(retErr, history.Close()) }()
	lg = history.Attach(lg)
	m := &Mosdns{
		dnsOnly:     cfg.Mode == dnsOnly,
		tokenAuth:   cfg.tokenAuth(),
		history:     history,
		logger:      lg,
		dataManager: data_provider.NewDataManager(),
		execs:       make(map[string]executable_seq.Executable),
		matchers:    make(map[string]executable_seq.Matcher),
		httpAPIMux:  http.NewServeMux(),
		metricsReg:  newMetricsReg(),
		sc:          safe_close.NewSafeClose(),
	}

	defer func() { retErr = errors.Join(retErr, m.shutdown()) }()
	var catalog []console.Server
	if cfg.Console != nil {
		catalog, err = consoleServers(cfg.Servers)
		if err != nil {
			return err
		}
		m.consolePath = base
		if m.dnsOnly {
			m.console, err = console.OpenDNS(cfg.Console.DataDir)
		} else {
			err = m.openConsole(cfg.Console, cfg.Servers, catalog)
		}
		if err != nil {
			return fmt.Errorf("console: %w", err)
		}
	}
	if !m.dnsOnly {
		m.httpAPIMux.Handle("/metrics", promhttp.HandlerFor(m.metricsReg, promhttp.HandlerOpts{}))
		m.httpAPIMux.HandleFunc("/debug/pprof/", pprof.Index)
		m.httpAPIMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		m.httpAPIMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		m.httpAPIMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		m.httpAPIMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	// Open one shared state database only if a configured plugin needs it.
	for _, pc := range cfg.Plugins {
		if pc.Type == "ecs_cache" || pc.Type == "ipapi_tag" || pc.Type == "hot_domain_record" {
			m.pluginState, err = pluginstate.Open(cfg.StateDir)
			if err != nil {
				lg.Warn("plugin state unavailable, using memory only", zap.Error(err))
			}
			break
		}
	}

	// Init data manager
	dupTag := make(map[string]struct{})
	for _, dpc := range cfg.DataProviders {
		if len(dpc.Tag) == 0 {
			continue
		}
		if _, ok := dupTag[dpc.Tag]; ok {
			return fmt.Errorf("duplicated provider tag %s", dpc.Tag)
		}
		dupTag[dpc.Tag] = struct{}{}

		dp, err := m.dataManager.NewDataProvider(lg, dpc)
		if err != nil {
			return fmt.Errorf("failed to init data provider %s, %w", dpc.Tag, err)
		}
		m.dataManager.AddDataProvider(dpc.Tag, dp)
	}

	// Init preset plugins
	for tag, f := range LoadNewPersetPluginFuncs() {
		p, err := f(NewBP(tag, "preset", m.logger, m))
		if err != nil {
			return fmt.Errorf("failed to init preset plugin %s, %w", tag, err)
		}
		m.addPlugin(p)
	}

	// Init plugins
	dupTag = make(map[string]struct{})
	for i, pc := range cfg.Plugins {
		if len(pc.Type) == 0 || len(pc.Tag) == 0 {
			continue
		}
		if _, dup := dupTag[pc.Tag]; dup {
			return fmt.Errorf("duplicated plugin tag %s", pc.Tag)
		}
		dupTag[pc.Tag] = struct{}{}

		m.logger.Info("loading plugin", zap.String("tag", pc.Tag), zap.String("type", pc.Type))
		p, err := NewPlugin(&pc, m.logger, m)
		if err != nil {
			return fmt.Errorf("failed to init plugin #%d, %w", i, err)
		}

		m.addPlugin(p)
		// Also add it to api mux if plugin implements http.Handler.
		if h, ok := p.(http.Handler); ok && !m.dnsOnly {
			m.httpAPIMux.Handle(fmt.Sprintf("/plugins/%s/", p.Tag()), h)
		}
	}

	if len(cfg.Servers) == 0 {
		return errors.New("no server is configured")
	}
	if m.console != nil {
		m.monitorCaches()
	}
	for i, sc := range cfg.Servers {
		var id string
		if m.console != nil {
			id = catalog[i].ID
		}
		if err := m.startServers(&sc, id); err != nil {
			return fmt.Errorf("failed to start server #%d, %w", i, err)
		}
	}

	// Start http api server
	if httpAddr := cfg.API.HTTP; len(httpAddr) > 0 {
		httpServer := &http.Server{
			Addr:    httpAddr,
			Handler: m.httpAPIMux,
		}
		m.sc.Attach(func(done func(), closeSignal <-chan struct{}) {
			defer done()
			errChan := make(chan error, 1)
			go func() {
				m.logger.Info("starting api http server", zap.String("addr", httpAddr))
				errChan <- httpServer.ListenAndServe()
			}()
			select {
			case err := <-errChan:
				m.sc.SendCloseSignal(err)
			case <-closeSignal:
				httpServer.Close()
			}
		})
	}

	time.AfterFunc(time.Second*1, func() {
		runtime.GC()
		debug.FreeOSMemory()
	})
	select {
	case <-m.sc.ReceiveCloseSignal():
	case <-ctx.Done():
		m.sc.SendCloseSignal(nil)
	}
	return m.sc.Err()
}

func (m *Mosdns) shutdown() error {
	m.queryMu.Lock()
	m.queryClosed = true
	m.queryMu.Unlock()
	m.sc.SendCloseSignal(nil)
	m.sc.Done()
	m.sc.CloseWait()
	m.queryWG.Wait()
	var err error
	for i := len(m.plugins) - 1; i >= 0; i-- {
		err = errors.Join(err, m.plugins[i].Close())
	}
	err = errors.Join(err, m.pluginState.Close())
	m.dataManager.Close()
	if m.console != nil {
		err = errors.Join(err, m.console.Close())
	}
	return err
}
func (m *Mosdns) beginQuery() bool {
	m.queryMu.Lock()
	defer m.queryMu.Unlock()
	if m.queryClosed {
		return false
	}
	m.queryWG.Add(1)
	return true
}
func (m *Mosdns) addPlugin(p Plugin) {
	m.plugins = append(m.plugins, p)
	t := p.Tag()
	if p, ok := p.(ExecutablePlugin); ok {
		m.execs[t] = p
	}
	if p, ok := p.(MatcherPlugin); ok {
		m.matchers[p.Tag()] = p
	}
}

// PluginState is shared for the lifetime of this instance. It is nil if storage is unavailable.
func (m *Mosdns) PluginState() *pluginstate.Store { return m.pluginState }

func (m *Mosdns) GetDataManager() *data_provider.DataManager {
	return m.dataManager
}

func (m *Mosdns) GetSafeClose() *safe_close.SafeClose {
	return m.sc
}

func (m *Mosdns) GetExecutables() map[string]executable_seq.Executable {
	return m.execs
}

func (m *Mosdns) GetMatchers() map[string]executable_seq.Matcher {
	return m.matchers
}

// GetMetricsReg returns a prometheus.Registerer with a prefix of "mosdns_"
func (m *Mosdns) GetMetricsReg() prometheus.Registerer {
	return prometheus.WrapRegistererWithPrefix("mosdns_", m.metricsReg)
}

// GetHTTPAPIMux returns the api http.ServeMux.
// The pattern "/plugins/plugin_tag/" has been registered if
// Plugin implements http.Handler interface.
// Plugin caller should register path that has "/plugins/plugin_tag/"
// prefix only.
func (m *Mosdns) GetHTTPAPIMux() *http.ServeMux {
	return m.httpAPIMux
}

func newMetricsReg() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	reg.MustRegister(collectors.NewGoCollector())
	return reg
}
