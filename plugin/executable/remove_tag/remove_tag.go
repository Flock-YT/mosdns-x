package remove_tag

import (
	"context"
	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
)

func init() {
	coremain.RegNewPersetPluginFunc("_remove_tag", func(bp *coremain.BP) (coremain.Plugin, error) { return &plugin{bp}, nil })
}

type plugin struct{ *coremain.BP }

func (p *plugin) Exec(ctx context.Context, q *query_context.Context, next executable_seq.ExecutableChainNode) error {
	q.ClearRequestTag()
	return executable_seq.ExecChainNode(ctx, q, next)
}
