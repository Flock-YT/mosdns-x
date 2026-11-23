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
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/query_context"
)

type LBNode struct {
	prev, next ExecutableChainNode
	branchNode []ExecutableChainNode
	p          uint32
	smart      *smartLBSelector
	boundaries []*smartLBBranchBoundary
	logger     *zap.Logger
}

func (lbn *LBNode) Next() ExecutableChainNode {
	return lbn.next
}

func (lbn *LBNode) LinkNext(n ExecutableChainNode) {
	lbn.next = n
	if lbn.smart != nil {
		for _, b := range lbn.boundaries {
			b.LinkNext(n)
		}
		return
	}
	for _, branch := range lbn.branchNode {
		if branch != nil {
			LastNode(branch).LinkNext(n)
		}
	}
}

type LBConfig struct {
	SmartSelection    string        `yaml:"smart_selection"`
	MaxQPSPerSequence *int          `yaml:"max_qps_per_sequence"`
	LoadBalance       []interface{} `yaml:"load_balance"`
}

func ParseLBNode(
	c *LBConfig,
	logger *zap.Logger,
	execs map[string]Executable,
	matchers map[string]Matcher,
) (*LBNode, error) {
	if c == nil {
		return nil, fmt.Errorf("missing load balance configuration")
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	mode := c.SmartSelection
	if mode != "" && mode != "chance" && mode != "load" {
		return nil, fmt.Errorf("smart_selection must be 'chance' or 'load'; omit it to use round robin")
	}
	maxQPS := 120
	if mode != "" && c.MaxQPSPerSequence != nil {
		maxQPS = *c.MaxQPSPerSequence
		if maxQPS < 1 {
			return nil, fmt.Errorf("max_qps_per_sequence must be positive when smart_selection is enabled")
		}
	}
	ps := make([]ExecutableChainNode, 0, len(c.LoadBalance))
	for i, subSequence := range c.LoadBalance {
		es, err := BuildExecutableLogicTree(subSequence, logger.Named("lb_seq_"+strconv.Itoa(i)), execs, matchers)
		if err != nil {
			return nil, fmt.Errorf("invalid load balance command #%d: %w", i, err)
		}
		ps = append(ps, es)
	}

	n := &LBNode{branchNode: ps, logger: logger}
	if mode != "" {
		n.smart = &smartLBSelector{branches: make([]smartLBBranch, len(ps)), mode: mode, maxQPS: maxQPS, anchor: time.Now()}
		for i, branch := range ps {
			b := &smartLBBranchBoundary{owner: n}
			if branch != nil {
				LastNode(branch).LinkNext(b)
			} else {
				ps[i] = b
			}
			n.boundaries = append(n.boundaries, b)
		}
	}
	return n, nil
}

func (lbn *LBNode) Exec(ctx context.Context, qCtx *query_context.Context, next ExecutableChainNode) error {
	if len(lbn.branchNode) == 0 {
		return ExecChainNode(ctx, qCtx, next)
	}

	if lbn.smart != nil {
		return lbn.execSmart(ctx, qCtx)
	}
	nextIdx := atomic.AddUint32(&lbn.p, 1) % uint32(len(lbn.branchNode))
	err := ExecChainNode(ctx, qCtx, lbn.branchNode[nextIdx])
	if err != nil {
		return fmt.Errorf("command sequence #%d: %w", nextIdx, err)
	}
	return nil
}
