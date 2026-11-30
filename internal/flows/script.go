package flows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/fastschema/qjs"
)

// script runs a Run Script operation in QuickJS compiled to WebAssembly.
// The sandbox has no network, no host functions and no file system beyond
// an empty temporary directory; the std and os modules are removed before
// user code runs. Memory is capped by QuickJS and time by the context.
//
// The code follows the reference CMS:
//
//	module.exports = async function (data) { return { … } }
func (eng *Engine) script(ctx context.Context, code string, data map[string]any) (result any, err error) {
	timeout := eng.ScriptTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	memory := eng.ScriptMemory
	if memory <= 0 {
		memory = 32 << 20
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "tsuzuri-script-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// A run that hits the time limit closes the module; the library panics
	// on every later call, which we turn into the timeout error.
	defer func() {
		if r := recover(); r != nil {
			result = nil
			if ctx.Err() != nil {
				err = &Error{Status: 500, Code: "script_timeout", Message: fmt.Sprintf("The script ran longer than %s.", timeout)}
			} else {
				err = &Error{Status: 500, Code: "script_failed", Message: fmt.Sprint("The script crashed: ", r)}
			}
		}
	}()
	rt, err := qjs.New(qjs.Option{CWD: dir, MemoryLimit: memory, MaxStackSize: 1 << 20, Context: ctx, CloseOnContextDone: true,
		Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return nil, err
	}
	defer rt.Close()
	input, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	in, _ := json.Marshal(string(input))
	wrapped := `delete globalThis.std; delete globalThis.os;
const module = { exports: undefined }; const exports = {};
(function (module, exports) {` + "\n" + code + "\n" + `})(module, exports);
if (typeof module.exports !== "function") throw new Error("Export a function: module.exports = async function (data) { … }");
const __out = await module.exports(JSON.parse(` + string(in) + `));
JSON.stringify(__out === undefined ? null : __out);`
	v, err := rt.Context().Eval("script.js", qjs.Code(wrapped), qjs.FlagAsync())
	if err != nil {
		return nil, scriptError(ctx, err, timeout)
	}
	if v.IsPromise() {
		if v, err = v.Await(); err != nil {
			return nil, scriptError(ctx, err, timeout)
		}
	}
	out := v.String()
	var parsed any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return nil, &Error{Status: 500, Code: "script_failed", Message: "The script's result isn't JSON."}
	}
	return parsed, nil
}

func scriptError(ctx context.Context, err error, timeout time.Duration) error {
	if ctx.Err() != nil {
		return &Error{Status: 500, Code: "script_timeout", Message: fmt.Sprintf("The script ran longer than %s.", timeout)}
	}
	msg := err.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	return &Error{Status: 500, Code: "script_failed", Message: msg}
}
