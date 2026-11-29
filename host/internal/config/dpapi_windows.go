//go:build windows

package config

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cryptprotectUIForbidden  = 0x01
	cryptprotectLocalMachine = 0x04
)

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func makeBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{
		cbData: uint32(len(b)),
		pbData: &b[0],
	}
}

func blobToBytes(b dataBlob) []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

// ProtectMachine encrypts plain using Windows DPAPI with machine scope (CRYPTPROTECT_LOCAL_MACHINE)
// so both run-console and the Phase 8 Windows Service on the same machine can unprotect it.
func ProtectMachine(plain []byte) ([]byte, error) {
	in := makeBlob(plain)
	var out dataBlob
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		uintptr(cryptprotectLocalMachine|cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("CryptProtectData failed: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	return blobToBytes(out), nil
}

// UnprotectMachine decrypts DPAPI-protected bytes on the same machine.
func UnprotectMachine(cipher []byte) ([]byte, error) {
	in := makeBlob(cipher)
	var out dataBlob
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("CryptUnprotectData failed: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	return blobToBytes(out), nil
}

// ApplyRestrictedACL sets a protected DACL granting Full Control ONLY to
// SYSTEM (SY), Administrators (BA), and the current user running run-console.
func ApplyRestrictedACL(path string) error {
	sddl := "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
	if sidStr := currentUserSIDString(); sidStr != "" && sidStr != "S-1-5-18" {
		sddl += fmt.Sprintf("(A;;FA;;;%s)", sidStr)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse SDDL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("SetNamedSecurityInfo(%s): %w", path, err)
	}
	return nil
}

func currentUserSIDString() string {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return ""
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return ""
	}
	s, err := tu.User.Sid.String()
	if err != nil {
		return ""
	}
	return s
}
