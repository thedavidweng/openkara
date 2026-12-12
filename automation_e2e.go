//go:build e2e

package main

import (
	"os"

	_ "github.com/egoist/mygo/plugins/automation"
)

func init() {
	sourcehostAllowLoopbackHTTP = true
	if name := os.Getenv("OPENKARA_INSTANCE_NAME"); name != "" {
		instanceName = name
	}
}
