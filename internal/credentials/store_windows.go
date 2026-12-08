//go:build windows

package credentials

import (
	"errors"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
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

var win32 struct {
	credWriteW   func(*credentialW) bool
	credReadW    func(*uint16, uint32, uint32, **credentialW) bool
	credDeleteW  func(*uint16, uint32, uint32) bool
	credFree     func(unsafe.Pointer)
	getLastError func() uint32
}

func init() {
	advapi32, err := syscall.LoadDLL("advapi32.dll")
	if err != nil {
		return
	}
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return
	}
	register := func(dst any, dll *syscall.DLL, name string) {
		proc, err := dll.FindProc(name)
		if err != nil {
			panic(err)
		}
		purego.RegisterFunc(dst, proc.Addr())
	}
	register(&win32.credWriteW, advapi32, "CredWriteW")
	register(&win32.credReadW, advapi32, "CredReadW")
	register(&win32.credDeleteW, advapi32, "CredDeleteW")
	register(&win32.credFree, advapi32, "CredFree")
	register(&win32.getLastError, kernel32, "GetLastError")
}

func targetName(service, account string) *uint16 {
	return &utf16.Encode([]rune(service + ":" + account + "\x00"))[0]
}

func (CredentialManagerStore) Get(service, account string) (string, error) {
	var credential *credentialW
	if !win32.credReadW(targetName(service, account), credTypeGeneric, 0, &credential) {
		if win32.getLastError() == errorNotFound {
			return "", Missing(service, account)
		}
		return "", ErrUnavailable
	}
	defer win32.credFree(unsafe.Pointer(credential))
	if credential.CredentialBlobSize == 0 || credential.CredentialBlob == nil {
		return "", nil
	}
	bytes := unsafe.Slice(credential.CredentialBlob, credential.CredentialBlobSize)
	return string(bytes), nil
}

func (CredentialManagerStore) Set(service, account, secret string) error {
	blob := []byte(secret)
	credential := credentialW{
		Type:               credTypeGeneric,
		TargetName:         targetName(service, account),
		CredentialBlobSize: uint32(len(blob)),
		Persist:            credPersistSession,
	}
	if len(blob) > 0 {
		credential.CredentialBlob = &blob[0]
	}
	if !win32.credWriteW(&credential) {
		return errors.Join(ErrUnavailable, syscall.Errno(win32.getLastError()))
	}
	return nil
}

func (CredentialManagerStore) Delete(service, account string) error {
	if !win32.credDeleteW(targetName(service, account), credTypeGeneric, 0) {
		if win32.getLastError() == errorNotFound {
			return nil
		}
		return ErrUnavailable
	}
	return nil
}
