//go:build darwin

package credentials

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	errSecSuccess      = 0
	errSecItemNotFound = -25300
	cfUTF8             = 0x08000100
)

type KeychainStore struct{}

func NewSystemStore() Store { return KeychainStore{} }

var keychainAPI struct {
	once sync.Once
	err  error

	secClassGenericPassword uintptr
	secClass                uintptr
	secAttrService          uintptr
	secAttrAccount          uintptr
	secValueData            uintptr
	secReturnData           uintptr
	secMatchLimit           uintptr
	secMatchLimitOne        uintptr
	cfBooleanTrue           uintptr

	cfDictionaryKeyCallbacks   uintptr
	cfDictionaryValueCallbacks uintptr

	cfRelease                 func(uintptr)
	cfDataCreate              func(uintptr, unsafe.Pointer, int) uintptr
	cfDataGetLength           func(uintptr) int
	cfDataGetBytePtr          func(uintptr) unsafe.Pointer
	cfStringCreateWithCString func(uintptr, string, uint32) uintptr
	cfDictionaryCreate        func(uintptr, unsafe.Pointer, unsafe.Pointer, int, uintptr, uintptr) uintptr
	memcpy                    func(unsafe.Pointer, uintptr, int) uintptr

	secItemAdd          func(uintptr, unsafe.Pointer) int32
	secItemCopyMatching func(uintptr, unsafe.Pointer) int32
	secItemUpdate       func(uintptr, uintptr) int32
	secItemDelete       func(uintptr) int32
}

func loadKeychainAPI() error {
	keychainAPI.once.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			keychainAPI.err = err
			return
		}
		security, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			keychainAPI.err = err
			return
		}
		if keychainAPI.cfDictionaryKeyCallbacks, err = purego.Dlsym(cf, "kCFTypeDictionaryKeyCallBacks"); err != nil {
			keychainAPI.err = err
			return
		}
		if keychainAPI.cfDictionaryValueCallbacks, err = purego.Dlsym(cf, "kCFTypeDictionaryValueCallBacks"); err != nil {
			keychainAPI.err = err
			return
		}
		memcpySym, err := purego.Dlsym(purego.RTLD_DEFAULT, "memcpy")
		if err != nil {
			keychainAPI.err = err
			return
		}
		purego.RegisterFunc(&keychainAPI.memcpy, memcpySym)
		constant := func(handle uintptr, name string) uintptr {
			sym, err := purego.Dlsym(handle, name)
			if err != nil {
				keychainAPI.err = err
				return 0
			}
			var value uintptr
			keychainAPI.memcpy(unsafe.Pointer(&value), sym, int(unsafe.Sizeof(value)))
			return value
		}
		keychainAPI.cfBooleanTrue = constant(cf, "kCFBooleanTrue")
		for name, target := range map[string]*uintptr{
			"kSecClass":                &keychainAPI.secClass,
			"kSecClassGenericPassword": &keychainAPI.secClassGenericPassword,
			"kSecAttrService":          &keychainAPI.secAttrService,
			"kSecAttrAccount":          &keychainAPI.secAttrAccount,
			"kSecValueData":            &keychainAPI.secValueData,
			"kSecReturnData":           &keychainAPI.secReturnData,
			"kSecMatchLimit":           &keychainAPI.secMatchLimit,
			"kSecMatchLimitOne":        &keychainAPI.secMatchLimitOne,
		} {
			*target = constant(security, name)
			if keychainAPI.err != nil {
				return
			}
		}
		register := func(dst any, handle uintptr, name string) {
			if keychainAPI.err != nil {
				return
			}
			if _, err := purego.Dlsym(handle, name); err != nil {
				keychainAPI.err = err
				return
			}
			purego.RegisterLibFunc(dst, handle, name)
		}
		register(&keychainAPI.cfRelease, cf, "CFRelease")
		register(&keychainAPI.cfDataCreate, cf, "CFDataCreate")
		register(&keychainAPI.cfDataGetLength, cf, "CFDataGetLength")
		register(&keychainAPI.cfDataGetBytePtr, cf, "CFDataGetBytePtr")
		register(&keychainAPI.cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		register(&keychainAPI.cfDictionaryCreate, cf, "CFDictionaryCreate")
		register(&keychainAPI.secItemAdd, security, "SecItemAdd")
		register(&keychainAPI.secItemCopyMatching, security, "SecItemCopyMatching")
		register(&keychainAPI.secItemUpdate, security, "SecItemUpdate")
		register(&keychainAPI.secItemDelete, security, "SecItemDelete")
		if keychainAPI.err == nil {
			for _, required := range []uintptr{keychainAPI.secClass, keychainAPI.secClassGenericPassword, keychainAPI.secAttrService, keychainAPI.secAttrAccount, keychainAPI.secValueData, keychainAPI.secReturnData, keychainAPI.secMatchLimit, keychainAPI.secMatchLimitOne, keychainAPI.cfBooleanTrue} {
				if required == 0 {
					keychainAPI.err = errors.New("keychain constants unavailable")
					break
				}
			}
		}
	})
	return keychainAPI.err
}

func keychainRelease(ref uintptr) {
	if ref != 0 {
		keychainAPI.cfRelease(ref)
	}
}

func keychainString(s string) uintptr {
	return keychainAPI.cfStringCreateWithCString(0, s, cfUTF8)
}

func keychainData(value []byte) uintptr {
	if len(value) == 0 {
		return keychainAPI.cfDataCreate(0, nil, 0)
	}
	return keychainAPI.cfDataCreate(0, unsafe.Pointer(&value[0]), len(value))
}

func keychainDictionary(keys, values []uintptr) uintptr {
	return keychainAPI.cfDictionaryCreate(0, unsafe.Pointer(&keys[0]), unsafe.Pointer(&values[0]), len(keys), keychainAPI.cfDictionaryKeyCallbacks, keychainAPI.cfDictionaryValueCallbacks)
}

func keychainQuery(service, account string) (uintptr, func()) {
	serviceRef, accountRef := keychainString(service), keychainString(account)
	if serviceRef == 0 || accountRef == 0 {
		keychainRelease(serviceRef)
		keychainRelease(accountRef)
		return 0, func() {}
	}
	keys := []uintptr{keychainAPI.secClass, keychainAPI.secAttrService, keychainAPI.secAttrAccount}
	values := []uintptr{keychainAPI.secClassGenericPassword, serviceRef, accountRef}
	query := keychainDictionary(keys, values)
	keychainRelease(serviceRef)
	keychainRelease(accountRef)
	return query, func() { keychainRelease(query) }
}

func keychainStatus(operation string, status int32) error {
	if status == errSecSuccess {
		return nil
	}
	return errors.Join(ErrUnavailable, fmt.Errorf("%s failed with OSStatus %d", operation, status))
}

func (KeychainStore) Get(service, account string) (string, error) {
	if err := loadKeychainAPI(); err != nil {
		return "", errors.Join(ErrUnavailable, err)
	}
	keys := []uintptr{keychainAPI.secClass, keychainAPI.secAttrService, keychainAPI.secAttrAccount, keychainAPI.secReturnData, keychainAPI.secMatchLimit}
	serviceRef, accountRef := keychainString(service), keychainString(account)
	if serviceRef == 0 || accountRef == 0 {
		keychainRelease(serviceRef)
		keychainRelease(accountRef)
		return "", errors.Join(ErrUnavailable, errors.New("could not build keychain query"))
	}
	values := []uintptr{keychainAPI.secClassGenericPassword, serviceRef, accountRef, keychainAPI.cfBooleanTrue, keychainAPI.secMatchLimitOne}
	fullQuery := keychainDictionary(keys, values)
	keychainRelease(serviceRef)
	keychainRelease(accountRef)
	if fullQuery == 0 {
		return "", errors.Join(ErrUnavailable, errors.New("could not build keychain query"))
	}
	defer keychainRelease(fullQuery)
	var result uintptr
	status := keychainAPI.secItemCopyMatching(fullQuery, unsafe.Pointer(&result))
	if status == errSecItemNotFound {
		return "", Missing(service, account)
	}
	if err := keychainStatus("SecItemCopyMatching", status); err != nil {
		return "", err
	}
	if result == 0 {
		return "", nil
	}
	defer keychainRelease(result)
	length := keychainAPI.cfDataGetLength(result)
	if length == 0 {
		return "", nil
	}
	return string(unsafe.Slice((*byte)(keychainAPI.cfDataGetBytePtr(result)), length)), nil
}

func (KeychainStore) Set(service, account, secret string) error {
	if err := loadKeychainAPI(); err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	query, cleanup := keychainQuery(service, account)
	if query == 0 {
		return errors.Join(ErrUnavailable, errors.New("could not build keychain query"))
	}
	defer cleanup()
	secretBytes := []byte(secret)
	data := keychainData(secretBytes)
	if data == 0 {
		return errors.Join(ErrUnavailable, errors.New("could not encode keychain secret"))
	}
	defer keychainRelease(data)
	update := keychainDictionary([]uintptr{keychainAPI.secValueData}, []uintptr{data})
	if update == 0 {
		return errors.Join(ErrUnavailable, errors.New("could not build keychain update"))
	}
	status := keychainAPI.secItemUpdate(query, update)
	keychainRelease(update)
	if status == errSecSuccess {
		return nil
	}
	if status != errSecItemNotFound {
		return keychainStatus("SecItemUpdate", status)
	}
	serviceRef, accountRef := keychainString(service), keychainString(account)
	if serviceRef == 0 || accountRef == 0 {
		keychainRelease(serviceRef)
		keychainRelease(accountRef)
		return errors.Join(ErrUnavailable, errors.New("could not build keychain item"))
	}
	keys := []uintptr{keychainAPI.secClass, keychainAPI.secAttrService, keychainAPI.secAttrAccount, keychainAPI.secValueData}
	values := []uintptr{keychainAPI.secClassGenericPassword, serviceRef, accountRef, data}
	item := keychainDictionary(keys, values)
	keychainRelease(serviceRef)
	keychainRelease(accountRef)
	if item == 0 {
		return errors.Join(ErrUnavailable, errors.New("could not build keychain item"))
	}
	defer keychainRelease(item)
	return keychainStatus("SecItemAdd", keychainAPI.secItemAdd(item, nil))
}

func (KeychainStore) Delete(service, account string) error {
	if err := loadKeychainAPI(); err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	query, cleanup := keychainQuery(service, account)
	if query == 0 {
		return errors.Join(ErrUnavailable, errors.New("could not build keychain query"))
	}
	defer cleanup()
	status := keychainAPI.secItemDelete(query)
	if status == errSecItemNotFound {
		return nil
	}
	return keychainStatus("SecItemDelete", status)
}
