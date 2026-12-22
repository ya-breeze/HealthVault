package backupapi

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// panicFrames describes the current stack by function, file basename and line.
// It omits directories and the recovered value, which can hold private data.
func panicFrames() string {
	pcs := make([]uintptr, 32)
	count := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:count])
	entries := make([]string, 0, 8)
	for len(entries) < cap(entries) {
		frame, more := frames.Next()
		function := frame.Function
		if slash := strings.LastIndex(function, "/"); slash >= 0 {
			function = function[slash+1:]
		}
		entries = append(entries, fmt.Sprintf("%s %s:%d", function, filepath.Base(frame.File), frame.Line))
		if !more {
			break
		}
	}
	if len(entries) == 0 {
		return "unknown"
	}
	return strings.Join(entries, ";")
}
