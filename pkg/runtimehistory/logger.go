package runtimehistory

import (
	"strings"
	"unicode"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// A separate core keeps the original file/terminal output and its level intact.
// Never enqueue zap.Field values. They may refer to a live query or reused buffer.
func (s *Store) Attach(logger *zap.Logger) *zap.Logger {
	if s == nil || s.inbox == nil {
		return logger
	}
	return logger.WithOptions(zap.WrapCore(func(core zapcore.Core) zapcore.Core {
		return zapcore.NewTee(core, historyCore{s})
	}))
}

type historyCore struct{ store *Store }

func (c historyCore) Enabled(l zapcore.Level) bool {
	return l >= zapcore.InfoLevel && l <= zapcore.ErrorLevel && c.store.enabled.Load()
}
func (c historyCore) With([]zapcore.Field) zapcore.Core { return c }
func (c historyCore) Check(e zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(e.Level) {
		return checked.AddCore(e, c)
	}
	return checked
}
func (c historyCore) Sync() error { return nil }

// Only known static messages are copied. DNS names can occur in the message
// itself, not just in the "query" field. Raw errors, request data and paths are
// never persisted. New dynamic messages get a generic event until reviewed.
var staticEvents = map[string]bool{
	"loading plugin": true, "starting api http server": true, "starting web console": true, "starting server": true,
	"file reloaded": true, "failed to reload file": true, "fs notify error": true, "failed to update data listener": true,
	"failed to re-watch file, auto reload may not work anymore": true,
	"cname matcher loaded": true, "ip matcher loaded": true, "client ip matcher loaded": true, "ecs ip matcher loaded": true,
	"domain matcher loaded": true, "redirect rules loaded": true,
	"failed to add elems to nftables": true, "failed to add response IP to ipset": true,
	"plugin state unavailable, using memory only": true,
	"prepare output": true, "publish hot domains": true, "save hot domain statistics": true,
	"hot domain migration or storage unavailable": true, "hot domain restore incomplete": true,
	"IP tag cache migration or storage unavailable": true, "IP tag cache restore incomplete": true, "IP tag cache persistence failed": true,
	"ECS cache migration or storage unavailable": true, "ECS cache restore incomplete": true, "ECS cache persistence failed": true,
	"upstream err": true, "handler err": true, "failed to unpack handler's response": true, "failed to write response": true,
	"smart load balance branch failed": true, "zero question": true, "entry returned an err": true,
	"entry returned an nil response": true, "handshake failed": true, "invalid msg": true, "sequence failed": true,
	"reference query routine err": true, "get msg key": true, "lookup cache": true, "cache store": true,
	"failed to refresh cache; old entry lifetime unchanged": true, "failed to store cache refresh; old entry lifetime unchanged": true,
	"protected DNS request failed": true, "redis temporarily disabled": true, "redis ping failed": true, "redis get": true,
	"redis data unpack error": true, "redis set": true, "redis pipeline set": true, "dbsize": true,
}

func component(name string) string {
	if name == "" {
		return "core"
	}
	if len(name) > 96 || len(name) == 43 {
		return "plugin"
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return "plugin"
		}
	}
	return name
}

func (c historyCore) Write(e zapcore.Entry, fields []zapcore.Field) error {
	msg := e.Message
	name := e.LoggerName
	if msg == "query summary" || msg == "query_summary" {
		return nil
	}
	for _, f := range fields {
		switch f.Key {
		case "uqid", "qname":
			// query_summary supports both custom plugin names and custom messages.
			return nil
		case "tag":
			if msg == "loading plugin" {
				name = f.String
			}
		}
	}
	if !staticEvents[msg] {
		if strings.HasPrefix(msg, "invalid question name:") {
			msg = "invalid question name"
		} else {
			msg = "其他运行事件，请查看原始输出"
		}
	}
	c.store.record(Entry{Time: c.store.now().UnixMilli(), Level: e.Level.CapitalString(), Component: component(name), Message: msg})
	return nil
}
