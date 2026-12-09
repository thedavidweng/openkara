package windows

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// emitter is a child emission in MyGo's immediate UI tree. The small helpers
// below keep repeated row/column/text structure declarative without moving any
// behavior out of the call site.
type emitter func()

func emitAll(children ...emitter) func() {
	return func() {
		for _, child := range children {
			if child != nil {
				child()
			}
		}
	}
}

func container(create func() ui.Element) func(style.Attr, ...emitter) ui.Element {
	return func(attrs style.Attr, children ...emitter) ui.Element {
		return create().Style(attrs).Children(emitAll(children...))
	}
}

func emittedContainer(make func(style.Attr, ...emitter) ui.Element) func(style.Attr, ...emitter) emitter {
	return func(attrs style.Attr, children ...emitter) emitter {
		return func() { make(attrs, children...) }
	}
}

var (
	makeRow    = container(ui.Row)
	emitRow    = emittedContainer(makeRow)
	makeColumn = container(ui.Column)
	makeBox    = container(ui.Box)
	emitColumn = emittedContainer(makeColumn)
	emitBox    = emittedContainer(makeBox)
)

func emitText[V ui.StringValue](value V, attrs ...style.Attr) emitter {
	return func() { ui.Text(value).Style(attrs...) }
}

func emitIf(cond bool, child emitter) emitter {
	if cond {
		return child
	}
	return nil
}
