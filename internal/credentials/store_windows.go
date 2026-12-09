//go:build windows

package credentials

import (
	"errors"
	"syscall"
	"unsafe"
)

const (
	credTypeGeneric    = 1
	credPersistSession = 1
	errorNotFound      = 1168
)

type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

type CredentialManagerStore struct{}

func NewSystemStore() Store { return CredentialManagerStore{} }

var (
	advapi32    = syscall.NewLazyDLL("advapi32.dll")
	credWriteW  = advapi32.NewProc("CredWriteW")
	credReadW   = advapi32.NewProc("CredReadW")
	credDeleteW = advapi32.NewProc("CredDeleteW")
	credFree    = advapi32.NewProc("CredFree")
)

func targetName(service, account string) *uint16 {
	target, _ := syscall.UTF16PtrFromString(service + ":" + account)
	return target
}

func (CredentialManagerStore) Get(service, account string) (string, error) {
	var credential *credentialW
	ok, _, errno := credReadW.Call(uintptr(unsafe.Pointer(targetName(service, account))), credTypeGeneric, 0, uintptr(unsafe.Pointer(&credential)))
	if ok == 0 {
		if errno == syscall.Errno(errorNotFound) {
			return "", Missing(service, account)
		}
		return "", errors.Join(ErrUnavailable, errno)
	}
	defer credFree.Call(uintptr(unsafe.Pointer(credential)))
	if credential.CredentialBlobSize == 0 || credential.CredentialBlob == nil {
		return "", nil
	}
	return string(unsafe.Slice(credential.CredentialBlob, credential.CredentialBlobSize)), nil
}

func (CredentialManagerStore) Set(service, account, secret string) error {
	blob := []byte(secret)
	credential := credentialW{Type: credTypeGeneric, TargetName: targetName(service, account), CredentialBlobSize: uint32(len(blob)), Persist: credPersistSession}
	if len(blob) > 0 {
		credential.CredentialBlob = &blob[0]
	}
	ok, _, errno := credWriteW.Call(uintptr(unsafe.Pointer(&credential)))
	if ok == 0 {
		return errors.Join(ErrUnavailable, errno)
	}
	return nil
}

func (CredentialManagerStore) Delete(service, account string) error {
	ok, _, errno := credDeleteW.Call(uintptr(unsafe.Pointer(targetName(service, account))), credTypeGeneric, 0)
	if ok != 0 || errno == syscall.Errno(errorNotFound) {
		return nil
	}
	return errors.Join(ErrUnavailable, errno)
}
