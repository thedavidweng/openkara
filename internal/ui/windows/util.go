package windows

import (
	"context"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"sync"
)

// runValue is the typed form of AppStore.RunValue: the type assertion is
// unavoidable only at the untyped store boundary, so keep it in one place.
func runValue[T any](store *appstate.Store, action string, fn func(context.Context) (T, error), apply func(T)) {
	store.RunValue(action, func(ctx context.Context) (any, error) { return fn(ctx) }, func(value any) { apply(value.(T)) })
}
func lockedValue[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
func whenElse[T any](cond func() bool, yes, no T) T {
	if cond() {
		return yes
	}
	return no
}
func choose[T any](cond bool, yes, no T) T {
	if cond {
		return yes
	}
	return no
}
