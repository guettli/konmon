package secretdata

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// maxIdentityFile: identity files larger than this are refused.
const maxIdentityFile = 1 << 20

// LoadIdentities reads the age identities (private keys) of a file: one
// per line as written by konmon secrets-keygen or age-keygen, or such a
// file encrypted with a passphrase (age -p, armored or not), then
// passphrase is asked for it. The errors never contain the content of the
// file.
func LoadIdentities(path string, passphrase func() (string, error)) ([]age.Identity, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxIdentityFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxIdentityFile {
		return nil, fmt.Errorf("%s: too large for an age identity file", path)
	}
	var r io.Reader = bytes.NewReader(b)
	switch {
	case bytes.HasPrefix(b, []byte(armor.Header)):
		r = armor.NewReader(r)
		fallthrough
	case bytes.HasPrefix(b, []byte("age-encryption.org/")):
		if passphrase == nil {
			return nil, fmt.Errorf("%s is encrypted with a passphrase: run konmon web in a terminal", path)
		}
		pass, err := passphrase()
		if err != nil {
			return nil, err
		}
		id, err := age.NewScryptIdentity(pass)
		if err != nil {
			return nil, err
		}
		d, err := age.Decrypt(r, id)
		if err != nil {
			var none *age.NoIdentityMatchError
			if errors.As(err, &none) {
				return nil, fmt.Errorf("%s: wrong passphrase", path)
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		plain, err := io.ReadAll(io.LimitReader(d, maxIdentityFile+1))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		r = bytes.NewReader(plain)
	}
	ids, err := age.ParseIdentities(bufio.NewReader(r))
	if err != nil {
		// age does not put key material into its errors.
		return nil, fmt.Errorf("%s: not an age identity file: %w", path, err)
	}
	return ids, nil
}
