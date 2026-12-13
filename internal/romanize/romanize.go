//go:build !js

// Package romanize embeds lyric-romanizer — the same JavaScript romanization
// engine the Rust/Tauri app runs in a worker — and evaluates it with moejs,
// so runtime romanization of lyrics matches main exactly. The kuromoji
// dictionary for Japanese is embedded gzipped and inflated on first use.
//
// bundle.mjs and dict/ are regenerated with generate.sh.
package romanize

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
)

//go:embed bundle.mjs
var bundleSource string

//go:embed dict/*.dat.gz
var dictFS embed.FS

// Engine is a single moejs runtime evaluating the romanizer bundle. The
// runtime is single-threaded, so calls serialize on the mutex; every script
// resolves through microtasks alone (the dictionary hook is synchronous),
// which the runtime drains before a call returns.
type Engine struct {
	mu       sync.Mutex
	rt       *moejs.Runtime
	romanize moejs.Hook
	readOut  moejs.Hook
	err      error
}

func New() *Engine { return &Engine{} }

func gunzipped(name string) ([]byte, error) {
	raw, err := fs.ReadFile(dictFS, "dict/"+name)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

func (e *Engine) initLocked() error {
	if e.rt != nil || e.err != nil {
		return e.err
	}
	rt := moejs.NewRuntime(moejs.Options{})
	loadDict := rt.Function("__kuromojiDictFile", 1, moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
		nameValue, err := rt.ToGo(args[0])
		if err != nil {
			return moejs.Undefined(), err
		}
		data, err := gunzipped(fmt.Sprint(nameValue))
		if err != nil {
			return moejs.Undefined(), err
		}
		arr, err := r.NewUint8Array(data, nil)
		if err != nil {
			return moejs.Undefined(), err
		}
		return engine.ObjectValue(arr), nil
	}))
	if err := rt.SetGlobal("__kuromojiDictFile", loadDict); err != nil {
		e.err = err
		return e.err
	}
	mod, err := moejs.Compile("romanizer.mjs", bundleSource)
	if err != nil {
		e.err = err
		return e.err
	}
	if err := rt.Load(mod); err != nil {
		e.err = err
		return e.err
	}
	romanize, err := mod.Hook("romanize")
	if err != nil {
		e.err = err
		return e.err
	}
	readOut, err := mod.Hook("readOut")
	if err != nil {
		e.err = err
		return e.err
	}
	e.rt, e.romanize, e.readOut = rt, romanize, readOut
	return nil
}

var languageOptions = map[string]string{
	"mandarin":   `{"script":"chinese","dialect":"mandarin"}`,
	"cantonese":  `{"script":"chinese","dialect":"cantonese"}`,
	"japanese":   `{"script":"japanese"}`,
	"korean":     `{"script":"korean"}`,
	"cyrillic":   `{"script":"cyrillic"}`,
	"thai":       `{"script":"thai"}`,
	"devanagari": `{"script":"devanagari"}`,
	"gujarati":   `{"script":"gujarati"}`,
	"gurmukhi":   `{"script":"gurmukhi"}`,
	"telugu":     `{"script":"telugu"}`,
	"kannada":    `{"script":"kannada"}`,
	"odia":       `{"script":"odia"}`,
	"tamil":      `{"script":"tamil"}`,
}

// RomanizeLines romanizes lyrics lines with the engine of the pinned song
// language, or the auto-detected one when language is empty or unknown.
func (e *Engine) RomanizeLines(lines []string, language string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.initLocked(); err != nil {
		return nil, err
	}
	rt := e.rt
	linesJSON, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}
	linesValue, err := rt.ParseJSONString(string(linesJSON))
	if err != nil {
		return nil, err
	}
	options := moejs.Undefined()
	if pinned, ok := languageOptions[language]; ok {
		if options, err = rt.ParseJSONString(pinned); err != nil {
			return nil, err
		}
	}
	if _, err := rt.Call(e.romanize, linesValue, options); err != nil {
		return nil, err
	}
	out, err := rt.Call(e.readOut)
	if err != nil {
		return nil, err
	}
	rt.ReleaseCallData()
	text, err := rt.ToGo(out)
	if err != nil {
		return nil, err
	}
	result, ok := text.(string)
	if !ok {
		return nil, errors.New("romanizer returned no result")
	}
	if len(result) >= 6 && result[:6] == "ERROR:" {
		return nil, errors.New(result)
	}
	var romanized []string
	if err := json.Unmarshal([]byte(result), &romanized); err != nil {
		return nil, err
	}
	for i, line := range lines {
		if i < len(romanized) && romanized[i] == "" {
			romanized[i] = line
		}
	}
	return romanized, nil
}
