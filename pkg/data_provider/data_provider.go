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

package data_provider

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"go.uber.org/zap"
)

type DataManager struct {
	pm      sync.RWMutex
	ps      map[string]*DataProvider
	watcher *sharedFileWatcher
}

type DataListener interface {
	Update(newData []byte) error
}

func NewDataManager() *DataManager {
	return &DataManager{
		ps: make(map[string]*DataProvider), watcher: newSharedFileWatcher(),
	}
}

func (m *DataManager) AddDataProvider(name string, p *DataProvider) {
	m.pm.Lock()
	defer m.pm.Unlock()
	m.ps[name] = p
}

func (m *DataManager) GetDataProvider(name string) *DataProvider {
	m.pm.RLock()
	defer m.pm.RUnlock()
	return m.ps[name]
}

type DataProviderConfig struct {
	Tag        string `yaml:"tag"`
	File       string `yaml:"file"`
	AutoReload bool   `yaml:"auto_reload"`
}

type DataProvider struct {
	logger     *zap.Logger
	file       string
	autoReload bool

	lm        sync.Mutex
	listeners map[DataListener]struct{}

	closed      bool
	watcher     *sharedFileWatcher
	watchPath   string
	ownsWatcher bool
	closeOnce   sync.Once
}

func NewDataProvider(lg *zap.Logger, cfg DataProviderConfig) (*DataProvider, error) {
	return newDataProvider(lg, cfg, newSharedFileWatcher(), true)
}
func (m *DataManager) NewDataProvider(lg *zap.Logger, cfg DataProviderConfig) (*DataProvider, error) {
	return newDataProvider(lg, cfg, m.watcher, false)
}
func newDataProvider(lg *zap.Logger, cfg DataProviderConfig, w *sharedFileWatcher, owns bool) (*DataProvider, error) {
	if lg == nil {
		lg = zap.NewNop()
	}
	p := &DataProvider{logger: lg, file: cfg.File, autoReload: cfg.AutoReload, watcher: w, ownsWatcher: owns}
	if _, err := p.GetData(); err != nil {
		return nil, err
	}
	if cfg.AutoReload {
		if err := w.Add(p); err != nil {
			if owns {
				w.Close()
			}
			return nil, fmt.Errorf("failed to start fs watcher, %w", err)
		}
	}
	return p, nil
}
func (ds *DataProvider) Close() {
	ds.closeOnce.Do(func() {
		ds.lm.Lock()
		ds.closed = true
		ds.listeners = nil
		ds.lm.Unlock()
		if ds.autoReload {
			ds.watcher.Remove(ds)
		}
		if ds.ownsWatcher {
			ds.watcher.Close()
		}
	})
}

// LoadAndAddListener loads the DataListener, returns any error that occurs, and
// add this DataListener to this DataProvider.
func (ds *DataProvider) LoadAndAddListener(l DataListener) error {
	b, err := ds.GetData()
	if err != nil {
		return err
	}

	if err := l.Update(b); err != nil {
		return err
	}

	ds.lm.Lock()
	if ds.closed {
		ds.lm.Unlock()
		return errors.New("data provider is closed")
	}
	if ds.listeners == nil {
		ds.listeners = make(map[DataListener]struct{})
	}
	ds.listeners[l] = struct{}{}
	ds.lm.Unlock()
	return nil
}

func (ds *DataProvider) DeleteListener(l DataListener) {
	ds.lm.Lock()
	defer ds.lm.Unlock()
	delete(ds.listeners, l)
}

func (ds *DataProvider) GetData() ([]byte, error) {
	return os.ReadFile(ds.file)
}

// pushData notify the notifier and trigger all listeners.
func (ds *DataProvider) pushData(newData []byte) {
	ds.lm.Lock()
	ls := make([]DataListener, 0, len(ds.listeners))
	for listener := range ds.listeners {
		ls = append(ls, listener)
	}
	ds.lm.Unlock()

	for _, l := range ls {
		if err := l.Update(newData); err != nil {
			ds.logger.Error(
				"failed to update data listener",
				zap.Error(err),
			)
		}
	}
}

func (m *DataManager) Close() {
	m.pm.Lock()
	providers := m.ps
	m.ps = make(map[string]*DataProvider)
	m.pm.Unlock()
	m.watcher.Close()
	for _, p := range providers {
		p.Close()
	}
}
