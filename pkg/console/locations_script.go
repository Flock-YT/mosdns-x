package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	quickjs "github.com/paralin/go-quickjs-wasi"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// Compile the trusted interpreter once, never the administrator's code. Each
// call gets its own anonymous WASI instance with no filesystem, environment,
// sockets, or Go callbacks. The interpreter backend works on 32-bit routers.
type locationVM struct {
	runtime wazero.Runtime
	module  wazero.CompiledModule
}

var loadLocationVM = sync.OnceValues(func() (*locationVM, error) {
	ctx := context.Background()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().
		WithMemoryLimitPages(96).WithCloseOnContextDone(true))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		rt.Close(ctx)
		return nil, err
	}
	mod, err := rt.CompileModule(ctx, quickjs.QuickJSWASM)
	if err != nil {
		rt.Close(ctx)
		return nil, err
	}
	return &locationVM{rt, mod}, nil
})

// Actual lookups, previews and syntax checks all share this process-wide cap.
var scriptSlots = make(chan struct{}, 2)

type scriptOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *scriptOutput) Write(p []byte) (int, error) {
	if o.buf.Len()+len(p) > 16<<10 {
		o.overflow = true
		return 0, io.ErrShortWrite
	}
	return o.buf.Write(p)
}

// User source is passed as a quoted function body. For syntax checks only
// construct the function. Neither errors nor raw output cross the API boundary.
func runLocationScript(ctx context.Context, source string, input, result any) error {
	select {
	case scriptSlots <- struct{}{}:
		defer func() { <-scriptSlots }()
	case <-ctx.Done():
		return invalid("脚本执行队列繁忙，请稍后重试")
	}
	vm, err := loadLocationVM()
	if err != nil {
		return invalid("脚本引擎不可用")
	}
	src, _ := json.Marshal("\"use strict\";\n" + source)
	code := "const fn = new Function('input'," + string(src) + ");"
	if result != nil {
		payload, err := json.Marshal(input)
		if err != nil {
			return invalid("无法编码脚本输入")
		}
		// Parse input as JSON. Treat keys such as __proto__ as ordinary
		// data, rather than object-literal prototype setters.
		quoted, _ := json.Marshal(string(payload))
		code += "print(JSON.stringify(fn(JSON.parse(" + string(quoted) + "))));"
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	out := new(scriptOutput)
	instance, err := vm.runtime.InstantiateModule(ctx, vm.module, wazero.NewModuleConfig().
		WithName("").WithArgs("qjs", "-e", code).WithSysWalltime().WithStdout(out))
	if instance != nil {
		instance.Close(context.Background())
	}
	if err != nil || out.overflow || ctx.Err() != nil {
		return invalid("脚本有误或超出运行限制，请检查语法、耗时和输出大小")
	}
	if result != nil {
		dec := json.NewDecoder(&out.buf)
		dec.DisallowUnknownFields()
		if dec.Decode(result) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
			return invalid("脚本返回的字段或格式有误")
		}
	}
	return nil
}
