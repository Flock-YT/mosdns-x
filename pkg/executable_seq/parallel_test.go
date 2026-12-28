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
	"errors"
	"testing"

	"github.com/miekg/dns"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/query_context"
)

func Test_ParallelNode(t *testing.T) {
	r1 := new(dns.Msg)
	r2 := new(dns.Msg)

	er := errors.New("")
	tests := []struct {
		name    string
		r1      *dns.Msg
		e1      error
		r2      *dns.Msg
		e2      error
		wantR   *dns.Msg
		wantErr bool
	}{
		{"failed #1", nil, er, nil, er, nil, true},
		{"failed #2", nil, nil, nil, nil, nil, true},
		{"p1 response #1", r1, nil, nil, nil, r1, false},
		{"p1 response #2", r1, nil, nil, er, r1, false},
		{"p2 response #1", nil, nil, r2, nil, r2, false},
		{"p2 response #2", nil, er, r2, nil, r2, false},
	}

	ctx := context.Background()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			execs := make(map[string]Executable)
			execs["p1"] = &DummyExecutable{
				WantSleep: 0,
				WantR:     tt.r1,
				WantErr:   tt.e1,
			}
			execs["p2"] = &DummyExecutable{
				WantSleep: 0,
				WantR:     tt.r2,
				WantErr:   tt.e2,
			}

			pc := &ParallelConfig{
				Parallel: []interface{}{"p1", "p2"},
			}

			parallelNode, err := ParseParallelNode(pc, zap.NewNop(), execs, nil)
			if err != nil {
				t.Fatal(err)
			}

			qCtx := query_context.NewContext(new(dns.Msg), nil)
			err = ExecChainNode(ctx, qCtx, WrapExecutable(parallelNode))
			if tt.wantErr != (err != nil) {
				t.Fatalf("execCmd() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantR != qCtx.R() {
				t.Fatalf("execCmd() qCtx.R() = %p, wantR %p", qCtx.R(), tt.wantR)
			}
		})
	}
}

func TestParallelResponseTrace(t *testing.T) {
	q := query_context.NewContext(new(dns.Msg), nil)
	q.Trace = new(query_context.ResponseTrace)
	winner, other := q.Copy(), q.Copy()
	winner.SetResponse(new(dns.Msg))
	winner.Trace.CacheHit = true
	other.Trace.Forwarded = true
	other.Trace.UpstreamECS = "192.0.2.0/24"
	if q.Trace.CacheHit || q.Trace.Forwarded || q.CopyForReplay().Trace != nil {
		t.Fatal("branch and replay traces must be independent")
	}
	results := make(chan *parallelECSResult, 2)
	results <- &parallelECSResult{qCtx: other, err: errors.New("no response")}
	results <- &parallelECSResult{qCtx: winner}
	if err := asyncWait(context.Background(), q, zap.NewNop(), results, 2); err != nil {
		t.Fatal(err)
	}
	if q.R() != winner.R() || !q.Trace.CacheHit || q.Trace.Forwarded || q.Trace.UpstreamECS != "" {
		t.Fatalf("wrong branch trace: %+v", q.Trace)
	}
	q.SetResponse(new(dns.Msg))
	if q.Trace.CacheHit {
		t.Fatal("replacement response inherited cache hit")
	}
}
