//go:build darwin

package credentials

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
)

type KeychainStore struct{}

func NewSystemStore() Store { return KeychainStore{} }

func (KeychainStore) Get(service, account string) (string, error) {
	cmd := exec.Command("security", "find-generic-password", "-s", service, "-a", account, "-w")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "could not be found") || strings.Contains(stderr.String(), "The specified item could not be found") {
			return "", Missing(service, account)
		}
		return "", errors.Join(ErrUnavailable, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (KeychainStore) Set(service, account, secret string) error {
	cmd := exec.Command("security", "add-generic-password", "-s", service, "-a", account, "-w", secret, "-U")
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.Join(ErrUnavailable, err, errors.New(strings.TrimSpace(string(out))))
	}
	return nil
}

func (KeychainStore) Delete(service, account string) error {
	cmd := exec.Command("security", "delete-generic-password", "-s", service, "-a", account)
	if err := cmd.Run(); err != nil {
		if _, getErr := (KeychainStore{}).Get(service, account); errors.Is(getErr, ErrNotFound) {
			return nil
		}
		return errors.Join(ErrUnavailable, err)
	}
	return nil
}
