//go:build !darwin

package syncengine

import "errors"

func systemMachineID() (string, error) {
	return "", errors.New("syncengine: machine id is unavailable on this platform")
}
