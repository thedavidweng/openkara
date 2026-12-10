package windows

import (
	"context"
	"sync"

	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.T(key, vars...)
	}
	return key
}

func runValue[T any](store *appstate.Store, action string, fn func(context.Context) (T, error), apply func(T)) {
	store.RunValue(action, func(ctx context.Context) (any, error) { return fn(ctx) }, func(value any) { apply(value.(T)) })
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func lockedValue[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
