// Package secrets stores SockNet's sensitive config values (passwords, private
// keys, passphrases) in the operating system's credential vault instead of the
// plaintext config file. On Windows this is the Credential Manager (advapi32
// Cred* API); other platforms report Supported() == false and the config stays
// plaintext.
//
// Values larger than a single credential blob (private keys can exceed the
// Windows limit) are transparently split across numbered chunk credentials.
package secrets

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNotFound is returned by Get when no credential exists under the name.
var ErrNotFound = errors.New("secret not found")

// targetPrefix namespaces all SockNet credentials in the system vault.
const targetPrefix = "SockNet/"

// chunkSize stays under CRED_MAX_CREDENTIAL_BLOB_SIZE (5*512 bytes) so large
// values (PEM private keys) survive the per-credential limit.
const chunkSize = 2048

// Supported reports whether this platform has a credential vault backend.
func Supported() bool { return osSupported() }

// Set stores data under the logical name, chunking as needed and removing any
// stale chunks from a previous, larger value.
func Set(name string, data []byte) error {
	if !osSupported() {
		return errors.New("credential vault is not supported on this platform")
	}
	if name == "" {
		return errors.New("empty secret name")
	}
	nchunks := (len(data) + chunkSize - 1) / chunkSize
	if nchunks == 0 {
		nchunks = 1
	}
	for i := 0; i < nchunks; i++ {
		end := (i + 1) * chunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := osSet(chunkTarget(name, i), data[i*chunkSize:end]); err != nil {
			return fmt.Errorf("store secret %q: %w", name, err)
		}
	}
	// Delete stale higher chunks left over from a previously larger value.
	for i := nchunks; ; i++ {
		if err := osDelete(chunkTarget(name, i)); err != nil {
			break
		}
	}
	return nil
}

// Get retrieves and reassembles the value stored under the logical name.
func Get(name string) ([]byte, error) {
	if !osSupported() {
		return nil, errors.New("credential vault is not supported on this platform")
	}
	data, err := osGet(chunkTarget(name, 0))
	if err != nil {
		return nil, err
	}
	for i := 1; ; i++ {
		chunk, err := osGet(chunkTarget(name, i))
		if err != nil {
			break
		}
		data = append(data, chunk...)
	}
	return data, nil
}

// Delete removes the value (all chunks) stored under the logical name. Deleting
// a name that does not exist is not an error.
func Delete(name string) error {
	if !osSupported() {
		return nil
	}
	if err := osDelete(chunkTarget(name, 0)); err != nil {
		return nil // absent already
	}
	for i := 1; ; i++ {
		if err := osDelete(chunkTarget(name, i)); err != nil {
			break
		}
	}
	return nil
}

// List returns the logical names of all stored SockNet secrets.
func List() ([]string, error) {
	if !osSupported() {
		return nil, nil
	}
	targets, err := osList(targetPrefix + "*")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, t := range targets {
		name := strings.TrimPrefix(t, targetPrefix)
		if strings.Contains(name, "#") {
			continue // continuation chunk of a large value
		}
		names = append(names, name)
	}
	return names, nil
}

// chunkTarget maps (logical name, chunk index) to a vault target name.
func chunkTarget(name string, i int) string {
	if i == 0 {
		return targetPrefix + name
	}
	return fmt.Sprintf("%s%s#%d", targetPrefix, name, i)
}
