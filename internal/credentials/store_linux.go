//go:build linux

package credentials

import (
	"errors"
	"os/exec"
	"strings"
)

type SecretServiceStore struct{}

func NewSystemStore() Store { return SecretServiceStore{} }

func (SecretServiceStore) Get(service, account string) (string, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", service, "account", account)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(strings.TrimSpace(string(exitErr.Stderr))) == 0 {
			return "", Missing(service, account)
		}
		return "", errors.Join(ErrUnavailable, err)
	}
	if len(out) == 0 {
		return "", Missing(service, account)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (SecretServiceStore) Set(service, account, secret string) error {
	cmd := exec.Command("secret-tool", "store", "--label", service+":"+account, "service", service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	out, err := cmd.CombinedOutput()
	return commandError(err, out)
}

func (SecretServiceStore) Delete(service, account string) error {
	cmd := exec.Command("secret-tool", "clear", "service", service, "account", account)
	out, err := cmd.CombinedOutput()
	return commandError(err, out)
}
