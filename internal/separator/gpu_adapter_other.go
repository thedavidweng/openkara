//go:build !darwin && !windows

package separator

import "errors"

func gpuAdapter() (string, error) { return "", errors.ErrUnsupported }
