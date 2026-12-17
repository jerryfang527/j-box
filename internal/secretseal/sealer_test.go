package secretseal

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestSealer(t *testing.T) (*Sealer, string) {
	t.Helper()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "seal.key")
	return NewSealer(keyPath), keyPath
}

func TestSealCreatesKeyFileAtomically(t *testing.T) {
	// Nested directory: createKeyFileAtomic must MkdirAll the parent.
	base := t.TempDir()
	keyPath := filepath.Join(base, "nested", "sub", "seal.key")
	s := NewSealer(keyPath)

	// Lazy loading: nothing on disk before first use.
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("key file must not exist before first Seal, stat err=%v", err)
	}

	sealed, err := s.Seal("top-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if !IsSealed(sealed) {
		t.Fatalf("sealed value missing prefix: %q", sealed)
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("key file mode = %o, want 600", got)
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read key file: %v", err)
	}
	if len(key) != KeySize {
		t.Fatalf("key length = %d, want %d", len(key), KeySize)
	}
	if info, err := os.Stat(filepath.Dir(keyPath)); err != nil {
		t.Fatalf("stat key dir: %v", err)
	} else if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("key dir mode = %o, want 700", got)
	}

	// No temp files left behind.
	entries, err := os.ReadDir(filepath.Dir(keyPath))
	if err != nil {
		t.Fatalf("read key dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".seal-tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	s, _ := newTestSealer(t)
	cases := []string{
		"sk-test-1234567890",
		"a",
		strings.Repeat("x", 4096),
		"密码-P@ssw0rd-🔐",
		"line1\nline2\ttab",
	}
	for _, want := range cases {
		sealed, err := s.Seal(want)
		if err != nil {
			t.Fatalf("Seal(%q): %v", want, err)
		}
		if !IsSealed(sealed) {
			t.Fatalf("Seal(%q) not prefixed: %q", want, sealed)
		}
		if strings.Contains(sealed, want) && len(want) > 3 {
			t.Fatalf("sealed value leaks plaintext: %q", sealed)
		}
		got, err := s.Open(sealed)
		if err != nil {
			t.Fatalf("Open(%q): %v", sealed, err)
		}
		if got != want {
			t.Fatalf("round trip = %q, want %q", got, want)
		}
	}
}

func TestSealRandomNonce(t *testing.T) {
	s, _ := newTestSealer(t)
	a, err := s.Seal("same-plaintext")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	b, err := s.Seal("same-plaintext")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if a == b {
		t.Fatalf("two seals of the same plaintext are identical: %q", a)
	}
	for _, v := range []string{a, b} {
		got, err := s.Open(v)
		if err != nil {
			t.Fatalf("Open(%q): %v", v, err)
		}
		if got != "same-plaintext" {
			t.Fatalf("Open = %q", got)
		}
	}
}

func TestSealEmptyStringUnchanged(t *testing.T) {
	s, keyPath := newTestSealer(t)
	got, err := s.Seal("")
	if err != nil {
		t.Fatalf("Seal empty: %v", err)
	}
	if got != "" {
		t.Fatalf("Seal empty = %q, want empty", got)
	}
	// Empty input must not touch the key file.
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Seal(\"\") must not create a key file, stat err=%v", err)
	}
	out, err := s.Open("")
	if err != nil || out != "" {
		t.Fatalf("Open empty = %q, %v", out, err)
	}
}

func TestSealIsIdempotent(t *testing.T) {
	s, _ := newTestSealer(t)
	sealed, err := s.Seal("idempotent-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	again, err := s.Seal(sealed)
	if err != nil {
		t.Fatalf("Seal(sealed): %v", err)
	}
	if again != sealed {
		t.Fatalf("Seal(sealed) = %q, want unchanged %q", again, sealed)
	}
	got, err := s.Open(again)
	if err != nil || got != "idempotent-secret" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	// A malformed "v1." payload is rejected instead of being double-sealed.
	if _, err := s.Seal("v1.not-a-valid-payload"); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("Seal(malformed v1.) err = %v, want ErrInvalidPayload", err)
	}
}

func TestOpenLegacyPlaintextPassthrough(t *testing.T) {
	s, keyPath := newTestSealer(t)
	for _, legacy := range []string{
		"plain-api-key",
		"v2.something",
		"x",
		"prefix v1. inside",
	} {
		got, err := s.Open(legacy)
		if err != nil {
			t.Fatalf("Open(%q) legacy: %v", legacy, err)
		}
		if got != legacy {
			t.Fatalf("Open(%q) = %q, want passthrough", legacy, got)
		}
	}
	// Legacy passthrough must not create or read the key file.
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy Open must not create key file, stat err=%v", err)
	}
}

func TestIsSealed(t *testing.T) {
	if IsSealed("") || IsSealed("plain") || IsSealed("v2.abc") {
		t.Fatal("IsSealed true for non-sealed values")
	}
	if !IsSealed("v1.abc") {
		t.Fatal("IsSealed false for v1. payload")
	}
}

func TestOpenTamperedCiphertext(t *testing.T) {
	s, _ := newTestSealer(t)
	sealed, err := s.Seal("tamper-me")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sealed, Prefix))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Flip a bit in the ciphertext (last byte).
	bad := append([]byte(nil), raw...)
	bad[len(bad)-1] ^= 0x01
	tampered := Prefix + base64.RawURLEncoding.EncodeToString(bad)
	if _, err := s.Open(tampered); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Open(tampered ciphertext) err = %v, want ErrKeyMismatch", err)
	}

	// Flip a bit in the nonce.
	badNonce := append([]byte(nil), raw...)
	badNonce[0] ^= 0x80
	if _, err := s.Open(Prefix + base64.RawURLEncoding.EncodeToString(badNonce)); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Open(tampered nonce) err = %v, want ErrKeyMismatch", err)
	}

	// Malformed payloads: bad base64, too short, bare prefix.
	for _, badValue := range []string{
		Prefix,
		Prefix + "!!!not-base64!!!",
		Prefix + base64.RawURLEncoding.EncodeToString(raw[:NonceSize+gcmTagSize-1]),
	} {
		if _, err := s.Open(badValue); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("Open(%q) err = %v, want ErrInvalidPayload", badValue, err)
		}
	}
}

func TestOpenWithWrongKeyFails(t *testing.T) {
	s1, _ := newTestSealer(t)
	sealed, err := s1.Seal("key-bound")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	s2, _ := newTestSealer(t) // different temp dir => different key
	// Make s2 materialize its own key file first.
	if _, err := s2.Seal("other-secret"); err != nil {
		t.Fatalf("Seal with s2: %v", err)
	}
	if _, err := s2.Open(sealed); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Open with other key err = %v, want ErrKeyMismatch", err)
	}
}

func TestOpenMissingKeyFileDoesNotCreateIt(t *testing.T) {
	s, keyPath := newTestSealer(t)
	if _, err := s.Open(Prefix + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, ErrKeyFileMissing) {
		t.Fatalf("Open without key err = %v, want ErrKeyFileMissing", err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open must not create key file, stat err=%v", err)
	}
}

func TestInvalidKeyLengthRejected(t *testing.T) {
	s, keyPath := newTestSealer(t)
	if err := os.WriteFile(keyPath, make([]byte, KeySize-1), 0o600); err != nil {
		t.Fatalf("write short key: %v", err)
	}
	if _, err := s.Seal("x"); !errors.Is(err, ErrInvalidKeyLength) {
		t.Fatalf("Seal with 31-byte key err = %v, want ErrInvalidKeyLength", err)
	}
}

func TestExistingKeyIsReusedAndChmodTightened(t *testing.T) {
	s1, keyPath := newTestSealer(t)
	sealed, err := s1.Seal("persisted")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	keyBefore, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	// Simulate a hand-copied key with lax permissions.
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	// A fresh Sealer (new process) must reuse the same key file.
	s2 := NewSealer(keyPath)
	got, err := s2.Open(sealed)
	if err != nil || got != "persisted" {
		t.Fatalf("Open with reloaded key = %q, %v", got, err)
	}
	keyAfter, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	if string(keyBefore) != string(keyAfter) {
		t.Fatal("key file was rewritten instead of reused")
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("key mode = %o, want 600 after reload", got)
	}
}

func TestRemoveKeyFile(t *testing.T) {
	s, keyPath := newTestSealer(t)
	sealed, err := s.Seal("before-remove")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := s.RemoveKeyFile(); err != nil {
		t.Fatalf("RemoveKeyFile: %v", err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("key file still present after RemoveKeyFile, err=%v", err)
	}
	if len(s.cachedKey) != 0 {
		t.Fatalf("cachedKey not cleared: len=%d", len(s.cachedKey))
	}
	// Old ciphertext cannot be opened: the key file is gone.
	if _, err := s.Open(sealed); !errors.Is(err, ErrKeyFileMissing) {
		t.Fatalf("Open after remove err = %v, want ErrKeyFileMissing", err)
	}
	// Removing again is a no-op.
	if err := s.RemoveKeyFile(); err != nil {
		t.Fatalf("second RemoveKeyFile: %v", err)
	}
	// Sealing again creates a brand new key; old ciphertext no longer opens.
	fresh, err := s.Seal("after-remove")
	if err != nil {
		t.Fatalf("Seal after remove: %v", err)
	}
	if got, err := s.Open(fresh); err != nil || got != "after-remove" {
		t.Fatalf("Open fresh = %q, %v", got, err)
	}
	if _, err := s.Open(sealed); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Open old ciphertext with new key err = %v, want ErrKeyMismatch", err)
	}
}

func TestKeyFileDeletedExternallyIsRecreated(t *testing.T) {
	s, keyPath := newTestSealer(t)
	if _, err := s.Seal("first"); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatalf("remove key file: %v", err)
	}
	// Cached key must be dropped because the file disappeared.
	sealed, err := s.Seal("second")
	if err != nil {
		t.Fatalf("Seal after external delete: %v", err)
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("key file not recreated: %v", err)
	}
	if got, err := s.Open(sealed); err != nil || got != "second" {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestNilSealer(t *testing.T) {
	var s *Sealer
	if _, err := s.Seal("x"); !errors.Is(err, ErrKeyFileMissing) {
		t.Fatalf("nil Seal err = %v", err)
	}
	if _, err := s.Open("v1.abc"); !errors.Is(err, ErrKeyFileMissing) {
		t.Fatalf("nil Open err = %v", err)
	}
	if err := s.RemoveKeyFile(); err != nil {
		t.Fatalf("nil RemoveKeyFile: %v", err)
	}
}

func TestConcurrentSealOpen(t *testing.T) {
	s, _ := newTestSealer(t)
	const goroutines = 16
	const iterations = 40

	var wg sync.WaitGroup
	errCh := make(chan error, goroutines*iterations*2)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				plain := "secret-" + string(rune('A'+g%26))
				sealed, err := s.Seal(plain)
				if err != nil {
					errCh <- err
					return
				}
				got, err := s.Open(sealed)
				if err != nil {
					errCh <- err
					return
				}
				if got != plain {
					errCh <- errors.New("round trip mismatch: " + got)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Seal/Open: %v", err)
	}
}

func TestConcurrentWithRemoveKeyFile(t *testing.T) {
	s, _ := newTestSealer(t)
	if _, err := s.Seal("warmup"); err != nil {
		t.Fatalf("warmup Seal: %v", err)
	}
	const goroutines = 8
	const iterations = 30

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				plain := "mixed-secret"
				// Key may vanish between calls; errors are expected, races and
				// panics are not.
				if sealed, err := s.Seal(plain); err == nil {
					if got, err := s.Open(sealed); err == nil && got != plain {
						t.Errorf("round trip = %q, want %q", got, plain)
					}
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_ = s.RemoveKeyFile()
		}
	}()
	wg.Wait()
}
