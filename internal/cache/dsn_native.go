//go:build !js

package cache

func SQLiteDSN(path string) string { return path }
