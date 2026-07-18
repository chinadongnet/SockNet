//go:build windows

package secrets

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows Credential Manager backend via advapi32's Cred* family. Credentials
// are stored as CRED_TYPE_GENERIC with LOCAL_MACHINE persistence, which keeps
// them across reboots, encrypted (DPAPI) under the current user account.

var (
	advapi32           = windows.NewLazySystemDLL("advapi32.dll")
	procCredWriteW     = advapi32.NewProc("CredWriteW")
	procCredReadW      = advapi32.NewProc("CredReadW")
	procCredDeleteW    = advapi32.NewProc("CredDeleteW")
	procCredEnumerateW = advapi32.NewProc("CredEnumerateW")
	procCredFree       = advapi32.NewProc("CredFree")
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
)

// credentialW mirrors the Win32 CREDENTIALW struct.
type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

func osSupported() bool { return true }

func osSet(target string, data []byte) error {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	userPtr, _ := windows.UTF16PtrFromString("SockNet")
	cred := credentialW{
		Type:               credTypeGeneric,
		TargetName:         targetPtr,
		Persist:            credPersistLocalMachine,
		UserName:           userPtr,
		CredentialBlobSize: uint32(len(data)),
	}
	if len(data) > 0 {
		cred.CredentialBlob = &data[0]
	}
	ret, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if ret == 0 {
		return callErr
	}
	return nil
}

func osGet(target string) ([]byte, error) {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil, err
	}
	var pcred *credentialW
	ret, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)), credTypeGeneric, 0,
		uintptr(unsafe.Pointer(&pcred)))
	if ret == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == windows.ERROR_NOT_FOUND {
			return nil, ErrNotFound
		}
		return nil, callErr
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(pcred)))
	if pcred.CredentialBlobSize == 0 || pcred.CredentialBlob == nil {
		return []byte{}, nil
	}
	blob := unsafe.Slice(pcred.CredentialBlob, pcred.CredentialBlobSize)
	out := make([]byte, len(blob))
	copy(out, blob)
	return out, nil
}

func osDelete(target string) error {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ret, _, callErr := procCredDeleteW.Call(
		uintptr(unsafe.Pointer(targetPtr)), credTypeGeneric, 0)
	if ret == 0 {
		return callErr
	}
	return nil
}

func osList(filter string) ([]string, error) {
	filterPtr, err := windows.UTF16PtrFromString(filter)
	if err != nil {
		return nil, err
	}
	var count uint32
	var pcreds **credentialW
	ret, _, callErr := procCredEnumerateW.Call(
		uintptr(unsafe.Pointer(filterPtr)), 0,
		uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&pcreds)))
	if ret == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == windows.ERROR_NOT_FOUND {
			return nil, nil // nothing stored yet
		}
		return nil, callErr
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(pcreds)))
	creds := unsafe.Slice(pcreds, count)
	names := make([]string, 0, count)
	for _, c := range creds {
		names = append(names, windows.UTF16PtrToString(c.TargetName))
	}
	return names, nil
}
