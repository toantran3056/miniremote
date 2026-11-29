//go:build windows

package encode

import (
	"testing"
)

func TestOpenH264Version(t *testing.T) {
	dllPath, err := FindOpenH264DLL()
	if err != nil {
		t.Fatalf("FindOpenH264DLL failed: %v", err)
	}
	ver, err := QueryOpenH264Version(dllPath)
	if err != nil {
		t.Fatalf("QueryOpenH264Version failed: %v", err)
	}
	t.Logf("Loaded OpenH264 %s from %s", ver.String(), ver.DLLPath)
	if ver.Major != 2 || ver.Minor != 7 || ver.Revision != 0 {
		t.Fatalf("unexpected OpenH264 version: got %s, want 2.7.0", ver.String())
	}
}
