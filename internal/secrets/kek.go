// Package secrets provides AEAD envelope encryption, KEK providers, and the SQLite-backed Vault.
package secrets

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// KEKSize is the required length in bytes of a 256-bit Key Encryption Key.
	KEKSize = 32

	// KeyringService is the OS keyring service name used by KeyringKEK.
	KeyringService = "threads-instagram-mcp"
	// KeyringUser is the OS keyring user name used by KeyringKEK.
	KeyringUser = "kek"

	// EnvKEKVar is the environment variable read by EnvKEK.
	EnvKEKVar = "THREADS_INSTAGRAM_MCP_KEK"
)

// errProviderAbsent marks a KEKProvider that is simply not configured/present
// so KEKChain can fall through to the next provider.
var errProviderAbsent = errors.New("secrets: kek provider absent")

type absentKEKError struct {
	err *errs.Error
}

func (e *absentKEKError) Error() string { return e.err.Error() }
func (e *absentKEKError) Unwrap() error { return e.err }
func (e *absentKEKError) Is(target error) bool {
	return target == errProviderAbsent
}

func newAbsentKEKError(msg, hint string) error {
	return &absentKEKError{
		err: errs.New(errs.CodeKEKUnavailable, msg, errs.WithHint(hint)),
	}
}

// KEKProvider supplies the active 32-byte Key Encryption Key and its stable identifier.
type KEKProvider interface {
	KEK(ctx context.Context) (id string, key []byte, err error)
}

// KEKID returns the hex-encoded first 8 bytes of SHA-256(key).
func KEKID(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

type staticKEK struct {
	id  string
	key []byte
}

// StaticKEK returns a KEKProvider backed by a fixed in-memory key.
// If id is empty, it is derived via KEKID(key).
func StaticKEK(id string, key []byte) KEKProvider {
	cp := make([]byte, len(key))
	copy(cp, key)
	if id == "" && len(cp) == KEKSize {
		id = KEKID(cp)
	}
	return &staticKEK{id: id, key: cp}
}

func (s *staticKEK) KEK(_ context.Context) (string, []byte, error) {
	if len(s.key) != KEKSize {
		return "", nil, errs.New(errs.CodeKEKUnavailable, "static KEK must be 32 bytes")
	}
	cp := make([]byte, len(s.key))
	copy(cp, s.key)
	id := s.id
	if id == "" {
		id = KEKID(cp)
	}
	return id, cp, nil
}

type keyringKEK struct{}

// KeyringKEK returns a KEKProvider that reads a base64-encoded 32-byte KEK from the OS keyring
// under service "threads-instagram-mcp" and user "kek".
func KeyringKEK() KEKProvider {
	return keyringKEK{}
}

func (keyringKEK) KEK(_ context.Context) (string, []byte, error) {
	val, err := keyring.Get(KeyringService, KeyringUser)
	if err != nil {
		return "", nil, newAbsentKEKError(
			"KEK not found in OS keyring",
			"store a base64-encoded 32-byte KEK in the OS keyring (threads-instagram-mcp/kek)",
		)
	}
	key, err := decodeBase64KEK(val)
	if err != nil {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"invalid KEK in OS keyring",
			errs.WithHint("store a base64-encoded 32-byte KEK in the OS keyring (threads-instagram-mcp/kek)"),
		)
	}
	return KEKID(key), key, nil
}

type envKEK struct{}

// EnvKEK returns a KEKProvider that reads a base64-encoded 32-byte KEK from THREADS_INSTAGRAM_MCP_KEK.
func EnvKEK() KEKProvider {
	return envKEK{}
}

func (envKEK) KEK(_ context.Context) (string, []byte, error) {
	val, ok := os.LookupEnv(EnvKEKVar)
	if !ok || strings.TrimSpace(val) == "" {
		return "", nil, newAbsentKEKError(
			"THREADS_INSTAGRAM_MCP_KEK is not set",
			"set THREADS_INSTAGRAM_MCP_KEK to a base64-encoded 32-byte key",
		)
	}
	key, err := decodeBase64KEK(val)
	if err != nil {
		// Never include the environment variable value in the error text.
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"invalid KEK in THREADS_INSTAGRAM_MCP_KEK: must be base64-encoded 32 bytes",
			errs.WithHint("set THREADS_INSTAGRAM_MCP_KEK to base64-encoded 32 random bytes"),
		)
	}
	return KEKID(key), key, nil
}

type fileKEK struct {
	path string
}

// FileKEK returns a KEKProvider that reads a 32-byte KEK (raw or base64-encoded) from path.
// The file must be a regular file with mode 0600 and owned by the current user.
func FileKEK(path string) KEKProvider {
	return &fileKEK{path: path}
}

func (f *fileKEK) KEK(_ context.Context) (string, []byte, error) {
	if strings.TrimSpace(f.path) == "" {
		return "", nil, newAbsentKEKError(
			"KEK file path is empty",
			"provide a KEK file with chmod 600",
		)
	}
	info, err := os.Stat(f.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, newAbsentKEKError(
				"KEK file does not exist",
				"create a KEK file with chmod 600",
			)
		}
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"unable to stat KEK file",
			errs.WithHint("ensure the KEK file is readable and has chmod 600"),
		)
	}
	if !info.Mode().IsRegular() {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"KEK path is not a regular file",
			errs.WithHint("use a regular file with chmod 600"),
		)
	}
	owner, ok := fileOwnerUID(info)
	if !ok {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"cannot verify KEK file ownership and 0600 permissions",
			errs.WithHint("use the OS keyring instead of a KEK file"),
		)
	}
	if info.Mode().Perm() != 0o600 {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"KEK file permissions must be 0600",
			errs.WithHint("run chmod 600 on the KEK file"),
		)
	}
	if int64(owner) != int64(os.Getuid()) {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"KEK file must be owned by the current user",
			errs.WithHint("change ownership to the current user and run chmod 600"),
		)
	}

	raw, err := os.ReadFile(f.path)
	if err != nil {
		return "", nil, errs.New(
			errs.CodeKEKUnavailable,
			"unable to read KEK file",
			errs.WithHint("ensure the KEK file is readable and has chmod 600"),
		)
	}
	var key []byte
	if len(raw) == KEKSize {
		key = make([]byte, KEKSize)
		copy(key, raw)
	} else {
		key, err = decodeBase64KEK(string(raw))
		if err != nil {
			return "", nil, errs.New(
				errs.CodeKEKUnavailable,
				"invalid KEK file contents: must be 32 raw bytes or base64-encoded 32 bytes",
				errs.WithHint("write 32 random bytes (or base64-encoded 32 bytes) to the KEK file with chmod 600"),
			)
		}
	}
	return KEKID(key), key, nil
}

type kekChain struct {
	providers []KEKProvider
}

// KEKChain tries providers in order and returns the first available KEK.
// If a provider is present but misconfigured (e.g. wrong file permissions or invalid env encoding),
// that error is returned immediately. If no provider is present, KEKChain returns errs.CodeKEKUnavailable
// with a hint naming the keyring, THREADS_INSTAGRAM_MCP_KEK env var, and file sources.
func KEKChain(providers ...KEKProvider) KEKProvider {
	cp := make([]KEKProvider, 0, len(providers))
	for _, p := range providers {
		if p != nil {
			cp = append(cp, p)
		}
	}
	return &kekChain{providers: cp}
}

func (c *kekChain) KEK(ctx context.Context) (string, []byte, error) {
	for _, p := range c.providers {
		id, key, err := p.KEK(ctx)
		if err == nil {
			return id, key, nil
		}
		if errors.Is(err, errProviderAbsent) {
			continue
		}
		return "", nil, err
	}
	return "", nil, errs.New(
		errs.CodeKEKUnavailable,
		"no KEK available from any configured provider",
		errs.WithHint("configure a KEK via OS keyring (threads-instagram-mcp/kek), THREADS_INSTAGRAM_MCP_KEK env var, or a chmod 600 KEK file"),
	)
}

func decodeBase64KEK(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, errors.New("empty")
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, errors.New("invalid base64")
	}
	if len(decoded) != KEKSize {
		clear(decoded)
		return nil, errors.New("invalid length")
	}
	return decoded, nil
}
