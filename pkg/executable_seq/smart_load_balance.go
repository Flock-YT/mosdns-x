package executable_seq

import (
	"context"
	"errors"
	"fmt"
	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/utils"
	"go.uber.org/zap"
	"sync"
)

type smartLBBranchBoundary struct {
	NodeLinker
	owner *LBNode
}
type smartLBObservationKey struct{ owner *LBNode }
type smartLBResult struct {
	hasResponse bool
	rcode       int
	contextErr  error
	err         error
}
type smartLBObservation struct {
	mu                sync.Mutex
	reached, finished bool
	result            smartLBResult
	commonErr         error
}

func smartLBResponse(ctx context.Context, q *query_context.Context, err error) smartLBResult {
	r := smartLBResult{contextErr: ctx.Err(), err: err}
	if msg := q.R(); msg != nil {
		r.hasResponse = true
		r.rcode = msg.Rcode
	}
	return r
}
func (b *smartLBBranchBoundary) Exec(ctx context.Context, q *query_context.Context, next ExecutableChainNode) error {
	observation, _ := ctx.Value(smartLBObservationKey{b.owner}).(*smartLBObservation)
	if observation == nil {
		return ExecChainNode(ctx, q, next)
	}
	observation.mu.Lock()
	if !observation.finished {
		observation.reached = true
		observation.result = smartLBResponse(ctx, q, nil)
	}
	observation.mu.Unlock()
	err := ExecChainNode(ctx, q, next)
	observation.mu.Lock()
	observation.commonErr = err
	observation.mu.Unlock()
	return err
}
func (o *smartLBObservation) finish(ctx context.Context, q *query_context.Context, err error) smartLBResult {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.finished = true
	if !o.reached {
		return smartLBResponse(ctx, q, err)
	}
	r := o.result
	if err != nil && !onlySmartLBCommonError(err, o.commonErr) {
		r.err = err
	}
	return r
}
func onlySmartLBCommonError(err, common error) bool {
	if common == nil || err == nil {
		return false
	}
	if e, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range e.Unwrap() {
			if !onlySmartLBCommonError(inner, common) {
				return false
			}
		}
		return true
	}
	return errors.Is(err, common)
}
func (lbn *LBNode) execSmart(ctx context.Context, q *query_context.Context) error {
	index, overflow := lbn.smart.selectBranch()
	lbn.logger.Debug("smart load balance selected", zap.Int("sequence", index), zap.String("mode", lbn.smart.mode), zap.Bool("qps_overflow", overflow))
	observation := new(smartLBObservation)
	err := ExecChainNode(context.WithValue(ctx, smartLBObservationKey{lbn}, observation), q, lbn.branchNode[index])
	result := observation.finish(ctx, q, err)
	if !errors.Is(result.contextErr, context.Canceled) && !(errors.Is(result.err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled)) {
		success := result.err == nil && result.contextErr == nil && result.hasResponse && (result.rcode == dns.RcodeSuccess || result.rcode == dns.RcodeNameError)
		lbn.smart.recordResult(index, success)
		if !success && !utils.IsErrorLogged(result.err) {
			lbn.logger.Warn("smart load balance branch failed", zap.Int("sequence", index), zap.Int("rcode", result.rcode), zap.Error(result.err))
			if result.err != nil && err != nil {
				err = utils.MarkErrorLogged(err)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("command sequence #%d: %w", index, err)
	}
	return nil
}
