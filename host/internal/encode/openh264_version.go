//go:build windows

package encode

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/openh264/include
#include <windows.h>
#include <stdlib.h>
#include "codec_api.h"

typedef void (__cdecl *PFN_WelsGetCodecVersionEx)(OpenH264Version* pVersion);

static int mr_openh264_get_version(const char* dllPath, OpenH264Version* outVer, DWORD* outErr) {
	HMODULE mod = LoadLibraryA(dllPath);
	if (!mod) {
		if (outErr) *outErr = GetLastError();
		return -1;
	}
	PFN_WelsGetCodecVersionEx fn = (PFN_WelsGetCodecVersionEx)GetProcAddress(mod, "WelsGetCodecVersionEx");
	if (!fn) {
		if (outErr) *outErr = GetLastError();
		FreeLibrary(mod);
		return -2;
	}
	fn(outVer);
	FreeLibrary(mod);
	return 0;
}
*/
import "C"
import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"
)

// DefaultOpenH264DLLName is the expected Cisco OpenH264 Win64 DLL filename.
const DefaultOpenH264DLLName = "openh264-2.7.0-win64.dll"

// OpenH264VersionInfo holds the version reported by the loaded OpenH264 DLL.
type OpenH264VersionInfo struct {
	Major    uint32
	Minor    uint32
	Revision uint32
	Reserved uint32
	DLLPath  string
}

func (v OpenH264VersionInfo) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Revision)
}

// FindOpenH264DLL searches for the OpenH264 DLL next to the executable,
// in the current working directory, or in third_party/openh264.
func FindOpenH264DLL() (string, error) {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, DefaultOpenH264DLLName),
			filepath.Join(exeDir, "..", "host", "third_party", "openh264", DefaultOpenH264DLLName),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, DefaultOpenH264DLLName),
			filepath.Join(wd, "third_party", "openh264", DefaultOpenH264DLLName),
			filepath.Join(wd, "..", "..", "third_party", "openh264", DefaultOpenH264DLLName),
			filepath.Join(wd, "host", "third_party", "openh264", DefaultOpenH264DLLName),
		)
	}

	for _, c := range candidates {
		if abs, err := filepath.Abs(c); err == nil {
			if st, err := os.Stat(abs); err == nil && !st.IsDir() {
				return abs, nil
			}
		}
	}
	return "", fmt.Errorf("openh264 DLL (%s) not found", DefaultOpenH264DLLName)
}

// QueryOpenH264Version loads the specified OpenH264 DLL via cgo and calls WelsGetCodecVersionEx.
func QueryOpenH264Version(dllPath string) (OpenH264VersionInfo, error) {
	cPath := C.CString(dllPath)
	defer C.free(unsafe.Pointer(cPath))

	var cVer C.OpenH264Version
	var winErr C.DWORD
	rc := C.mr_openh264_get_version(cPath, &cVer, &winErr)
	if rc != 0 {
		return OpenH264VersionInfo{}, fmt.Errorf("openh264 query failed (rc=%d, winErr=%d) for %s", int(rc), uint32(winErr), dllPath)
	}
	return OpenH264VersionInfo{
		Major:    uint32(cVer.uMajor),
		Minor:    uint32(cVer.uMinor),
		Revision: uint32(cVer.uRevision),
		Reserved: uint32(cVer.uReserved),
		DLLPath:  dllPath,
	}, nil
}
