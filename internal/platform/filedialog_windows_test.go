//go:build windows

package platform

import (
	"testing"
	"unsafe"
)

func TestWin32OpenFileNameStructSizeAndFilterEncoding(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		// On 64-bit Windows (amd64/arm64), sizeof(OPENFILENAMEW) in commdlg.h is 152 bytes.
		if got := unsafe.Sizeof(openFileNameW{}); got != 152 {
			t.Fatalf("sizeof(openFileNameW) on 64-bit Windows = %d, want 152", got)
		}
	}

	buf := buildWin32FilterUTF16(DefaultProfileFileFilters())
	if len(buf) < 4 || buf[len(buf)-1] != 0 || buf[len(buf)-2] != 0 {
		t.Fatalf("expected double-NUL termination on Win32 filter buffer, got tail: %v", buf)
	}
}
