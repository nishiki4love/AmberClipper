//go:build darwin

package ocr

import (
	"fmt"
	"os"

	"github.com/ebitengine/purego"
)

/**
 * openONNXRuntimeLibrary 使用 purego（零 cgo）在受控候选路径中探测并加载 libonnxruntime.dylib，
 * 并校验 OrtGetApiBase 导出符号存在，确保运行库接口契约有效。
 */
func openONNXRuntimeLibrary(candidatePaths []string) (string, uintptr, error) {
	var lastErr error
	for _, p := range candidatePaths {
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			lastErr = err
			continue
		}
		handle, err := purego.Dlopen(p, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			lastErr = err
			continue
		}
		if _, err := purego.Dlsym(handle, "OrtGetApiBase"); err != nil {
			_ = purego.Dlclose(handle)
			lastErr = err
			continue
		}
		return p, handle, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("libonnxruntime.dylib not found in candidate paths")
	}
	return "", 0, lastErr
}

func closeONNXRuntimeLibrary(handle uintptr) error {
	return purego.Dlclose(handle)
}
