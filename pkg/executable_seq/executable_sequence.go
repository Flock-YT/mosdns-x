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

package executable_seq

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"reflect"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/utils"
)

// BuildExecutableLogicTree parses in into a ExecutableChainNode.
// in can be: (a / a slice of) Executable,
// (a / a slice of) string that map to an Executable in execs,
// (a / a slice of) map[string]interface{}, which can be parsed to FallbackConfig, ParallelConfig or ConditionNodeConfig,
// a []interface{} that contains all the above.
func BuildExecutableLogicTree(
	in interface{},
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (ExecutableChainNode, error) {
	switch v := in.(type) {
	case ExecutableChainNode:
		return v, nil

	case Executable:
		return WrapExecutable(v), nil

	case []interface{}:
		var rootNode ExecutableChainNode
		var tailNode ExecutableChainNode
		for i, elem := range v {
			nodeLogger := logger.Named("node_" + strconv.Itoa(i))
			n, err := BuildExecutableLogicTree(elem, nodeLogger, execs, matchers)
			if err != nil {
				return nil, fmt.Errorf("invalid cmd at #%d: %w", i, err)
			}

			if rootNode == nil {
				rootNode = n
			}
			if tailNode != nil {
				tailNode.LinkNext(n)
			}
			tailNode = n
		}
		return rootNode, nil

	case string:
		return buildExecutableCall(v, execs)

	case map[string]interface{}:
		switch {
		case hasKey(v, "if") || hasKey(v, "if_and"): // if block
			ec, err := parseIfBlockFromMap(v, logger, execs, matchers)
			if err != nil {
				return nil, fmt.Errorf("invalid if section: %w", err)
			}
			return ec, nil
		case hasKey(v, "parallel"): // parallel
			ec, err := parseParallelNodeFromMap(v, logger, execs, matchers)
			if err != nil {
				return nil, fmt.Errorf("invalid parallel section: %w", err)
			}
			return ec, nil
		case hasKey(v, "load_balance"): // load balance
			ec, err := parseLBNodeFromMap(v, logger, execs, matchers)
			if err != nil {
				return nil, fmt.Errorf("invalid load balance section: %w", err)
			}
			return ec, nil
		case hasKey(v, "primary") || hasKey(v, "secondary"): // fallback
			ec, err := parseFallbackNodeFromMap(v, logger, execs, matchers)
			if err != nil {
				return nil, fmt.Errorf("invalid fallback section: %w", err)
			}
			return ec, nil
		default:
			return nil, errors.New("unknown section")
		}
	default:
		return nil, fmt.Errorf("unexpected type: %s", reflect.TypeOf(in).String())
	}
}

func parseIfBlockFromMap(
	m map[string]interface{},
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (ExecutableChainNode, error) {
	conf := new(ConditionNodeConfig)
	err := utils.WeakDecode(m, conf)
	if err != nil {
		return nil, err
	}

	e, err := ParseConditionNode(conf, logger, execs, matchers)
	if err != nil {
		return nil, err
	}

	return e, nil
}

func parseParallelNodeFromMap(
	m map[string]interface{},
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (ExecutableChainNode, error) {
	conf := new(ParallelConfig)
	err := utils.WeakDecode(m, conf)
	if err != nil {
		return nil, err
	}
	e, err := ParseParallelNode(conf, logger, execs, matchers)
	if err != nil {
		return nil, err
	}

	return WrapExecutable(e), nil
}

func parseFallbackNodeFromMap(
	m map[string]interface{},
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (ExecutableChainNode, error) {
	conf := new(FallbackConfig)
	err := utils.WeakDecode(m, conf)
	if err != nil {
		return nil, err
	}
	e, err := ParseFallbackNode(conf, logger, execs, matchers)
	if err != nil {
		return nil, err
	}

	return WrapExecutable(e), nil
}

func parseLBNodeFromMap(
	m map[string]interface{},
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (ExecutableChainNode, error) {
	found := false
	for key, val := range m {
		if strings.EqualFold(key, "smart_selection") {
			if found {
				return nil, fmt.Errorf("smart_selection must not be specified more than once")
			}
			found = true
			if val != "chance" && val != "load" {
				return nil, fmt.Errorf("smart_selection must be 'chance' or 'load'; omit it to use round robin")
			}
		}
	}
	conf := new(LBConfig)
	err := utils.WeakDecode(m, conf)
	if err != nil {
		return nil, err
	}
	e, err := ParseLBNode(conf, logger, execs, matchers)
	if err != nil {
		return nil, err
	}

	return e, nil
}

func hasKey(m map[string]interface{}, key string) bool {
	_, ok := m[key]
	return ok
}

type ArgumentedExecutable interface {
	BindExecutableArgs([]string) (Executable, error)
}

func buildExecutableCall(command string, execs map[string]Executable) (ExecutableChainNode, error) {
	if !strings.Contains(command, ",") {
		exec := execs[command]
		if exec == nil {
			return nil, fmt.Errorf("can not find execuable %s", command)
		}
		return bindExecutable(command, exec, nil)
	}
	r := csv.NewReader(strings.NewReader(command))
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("invalid executable call %q: %w", command, err)
	}
	if len(records) != 1 || len(records[0]) == 0 {
		return nil, fmt.Errorf("invalid executable call %q", command)
	}
	fields := records[0]
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	tag := fields[0]
	if tag == "" {
		return nil, fmt.Errorf("invalid executable call %q: empty tag", command)
	}
	exec := execs[tag]
	if exec == nil {
		return nil, fmt.Errorf("can not find execuable %s", tag)
	}
	return bindExecutable(tag, exec, fields[1:])
}

const requestTagPlaceholder = "{request.tag}"

func bindExecutable(tag string, exec Executable, args []string) (ExecutableChainNode, error) {
	binder, ok := exec.(ArgumentedExecutable)
	if !ok {
		if len(args) > 0 {
			return nil, fmt.Errorf("execuable %s does not accept arguments", tag)
		}
		return WrapExecutable(exec), nil
	}
	bound, err := binder.BindExecutableArgs(args)
	if err != nil {
		return nil, fmt.Errorf("invalid arguments for execuable %s: %w", tag, err)
	}
	if bound == nil {
		return nil, fmt.Errorf("execuable %s returned a nil bound executable", tag)
	}
	for _, arg := range args {
		if strings.Contains(arg, requestTagPlaceholder) {
			return WrapExecutable(&runtimeArgumentedExecutable{tag, binder, args}), nil
		}
	}
	return WrapExecutable(bound), nil
}

type runtimeArgumentedExecutable struct {
	tag       string
	exec      ArgumentedExecutable
	templates []string
}

func (e *runtimeArgumentedExecutable) Exec(ctx context.Context, q *query_context.Context, next ExecutableChainNode) error {
	if !q.HasRequestTag() {
		return fmt.Errorf("cannot resolve %s for execuable %s: request has no tag", requestTagPlaceholder, e.tag)
	}
	args := make([]string, len(e.templates))
	for i, t := range e.templates {
		args[i] = strings.ReplaceAll(t, requestTagPlaceholder, q.GetRequestTag())
	}
	bound, err := e.exec.BindExecutableArgs(args)
	if err != nil {
		return fmt.Errorf("invalid runtime arguments for execuable %s: %w", e.tag, err)
	}
	if bound == nil {
		return fmt.Errorf("execuable %s returned a nil bound executable", e.tag)
	}
	return bound.Exec(ctx, q, next)
}
