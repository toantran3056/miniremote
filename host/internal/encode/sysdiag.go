//go:build windows

package encode

/*
#cgo CFLAGS: -O2
#cgo LDFLAGS: -ldxgi -lmfplat -lmfuuid -lole32 -luuid
#include "sysdiag_c.h"
*/
import "C"
import (
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// HardwareInfo summarizes host CPU, GPU(s), and Media Foundation hardware H.264 encoders.
type HardwareInfo struct {
	CPUName       string
	CPUCores      int
	GPUs          []string
	MFH264HWEncs  []string
}

// DetectHardware probes CPU, DXGI GPUs, and Media Foundation hardware H.264 encoders.
func DetectHardware() HardwareInfo {
	info := HardwareInfo{
		CPUName:  readCPUName(),
		CPUCores: runtime.NumCPU(),
	}

	buf := make([]byte, 4096)
	if n := C.mr_enum_gpus((*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf))); n > 0 {
		info.GPUs = splitNonEmptyLines(C.GoString((*C.char)(unsafe.Pointer(&buf[0]))))
	}
	buf[0] = 0
	if n := C.mr_enum_mf_h264_hw_encoders((*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf))); n > 0 {
		info.MFH264HWEncs = splitNonEmptyLines(C.GoString((*C.char)(unsafe.Pointer(&buf[0]))))
	}
	return info
}

func readCPUName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return "Unknown CPU"
	}
	defer k.Close()
	s, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return "Unknown CPU"
	}
	return strings.TrimSpace(s)
}

func splitNonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
