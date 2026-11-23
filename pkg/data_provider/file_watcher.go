package data_provider

import (
	"errors"
	"github.com/fsnotify/fsnotify"
	"go.uber.org/zap"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Each file has a single kernel watch, including when several providers subscribe.
type sharedFileWatcher struct {
	mu          sync.Mutex
	wg          sync.WaitGroup
	watcher     *fsnotify.Watcher
	files       map[string]*watchedFile
	logger      *zap.Logger
	closed      bool
	reloadDelay time.Duration
}
type watchedFile struct {
	providers  map[*DataProvider]struct{}
	timer      *time.Timer
	generation uint64
	pending    fsnotify.Op
}

func newSharedFileWatcher() *sharedFileWatcher {
	return &sharedFileWatcher{files: make(map[string]*watchedFile), reloadDelay: time.Second}
}
func (s *sharedFileWatcher) Add(p *DataProvider) error {
	if p == nil {
		return errors.New("data provider is nil")
	}
	path, err := filepath.Abs(p.file)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("filesystem watcher is closed")
	}
	if s.watcher == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			return err
		}
		s.watcher = w
		s.logger = p.logger
		s.wg.Add(1)
		go s.run(w)
	}
	target := s.files[path]
	if target == nil {
		if err := s.watcher.Add(path); err != nil {
			return err
		}
		target = &watchedFile{providers: make(map[*DataProvider]struct{})}
		s.files[path] = target
	}
	target.providers[p] = struct{}{}
	p.watchPath = path
	return nil
}
func (s *sharedFileWatcher) Remove(p *DataProvider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := s.files[p.watchPath]
	if target == nil {
		return
	}
	delete(target.providers, p)
	if len(target.providers) == 0 {
		s.stopTimerLocked(target)
		delete(s.files, p.watchPath)
		_ = s.watcher.Remove(p.watchPath)
	}
}
func (s *sharedFileWatcher) stopTimerLocked(target *watchedFile) {
	if target.timer != nil && target.timer.Stop() {
		s.wg.Done()
	}
	target.timer = nil
	target.generation++
}
func (s *sharedFileWatcher) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.closed = true
	for _, t := range s.files {
		s.stopTimerLocked(t)
	}
	clear(s.files)
	w := s.watcher
	s.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	s.wg.Wait()
}
func (s *sharedFileWatcher) run(w *fsnotify.Watcher) {
	defer s.wg.Done()
	for {
		select {
		case e, ok := <-w.Events:
			if !ok {
				return
			}
			s.schedule(e)
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			s.logger.Error("fs notify error", zap.Error(err))
		}
	}
}
func (s *sharedFileWatcher) schedule(e fsnotify.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := s.files[e.Name]
	if s.closed || target == nil {
		return
	}
	s.stopTimerLocked(target)
	generation := target.generation
	target.pending |= e.Op
	s.wg.Add(1)
	target.timer = time.AfterFunc(s.reloadDelay, func() {
		defer s.wg.Done()
		s.reload(e.Name, target, generation)
	})
}
func (s *sharedFileWatcher) reload(path string, target *watchedFile, generation uint64) {
	s.mu.Lock()
	if s.closed || s.files[path] != target || target.generation != generation {
		s.mu.Unlock()
		return
	}
	target.timer = nil
	pending := target.pending
	target.pending = 0
	if pending&(fsnotify.Remove|fsnotify.Rename) != 0 {
		if err := s.watcher.Add(path); err != nil {
			s.logger.Error("failed to re-watch file, auto reload may not work anymore", zap.String("file", path), zap.Error(err))
		}
	}
	providers := make([]*DataProvider, 0, len(target.providers))
	for p := range target.providers {
		providers = append(providers, p)
	}
	s.mu.Unlock()
	b, err := os.ReadFile(path)
	if err != nil {
		s.logger.Error("failed to reload file", zap.String("file", path), zap.Error(err))
		return
	}
	s.logger.Info("file reloaded", zap.String("file", path))
	for _, p := range providers {
		p.pushData(b)
	}
}
