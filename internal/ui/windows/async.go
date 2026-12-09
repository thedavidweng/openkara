package windows

import (
	"context"

	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// runValue is the typed form of AppStore.RunValue: the type assertion is
// unavoidable only at the untyped store boundary, so keep it in one place.
func runValue[T any](store *uistate.AppStore, action string, fn func(context.Context) (T, error), apply func(T)) {
	store.RunValue(action, func(ctx context.Context) (any, error) {
		return fn(ctx)
	}, func(value any) {
		apply(value.(T))
	})
}
