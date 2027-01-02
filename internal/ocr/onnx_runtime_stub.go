//go:build !darwin

package ocr

import "fmt"

func openONNXRuntimeLibrary(_ []string) (string, uintptr, error) {
	return "", 0, fmt.Errorf("onnx runtime purego loader not yet enabled on this platform")
}

func closeONNXRuntimeLibrary(_ uintptr) error {
	return nil
}
