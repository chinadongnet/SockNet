//go:build !windows

package secrets

import "errors"

// Non-Windows platforms have no vault backend yet; the config stays plaintext.

var errUnsupported = errors.New("credential vault is not supported on this platform")

func osSupported() bool { return false }

func osSet(string, []byte) error      { return errUnsupported }
func osGet(string) ([]byte, error)    { return nil, errUnsupported }
func osDelete(string) error           { return errUnsupported }
func osList(string) ([]string, error) { return nil, errUnsupported }
