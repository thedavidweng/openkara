package windows

import "github.com/egoist/mygo/style"

func not(cond func() bool) func() bool {
	return func() bool { return !cond() }
}

func whenElse[T any](cond func() bool, yes, no T) T {
	if cond() {
		return yes
	}
	return no
}

func whenElseAttr(cond func() bool, yes, no style.Attr) style.Attr {
	return style.Of(style.When(cond, yes), style.When(not(cond), no))
}
