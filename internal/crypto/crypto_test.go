package crypto

import (
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

func TestHashAgilityAndValidation(t *testing.T) {
	data := []byte("universal recovery engine test payload")
	for _, algo := range []string{HashSHA256, HashBLAKE2b256} {
		d, err := DigestBytes(algo, data)
		if err != nil {
			t.Fatalf("DigestBytes(%s): %v", algo, err)
		}
		if !strings.HasPrefix(d, algo+":") {
			t.Fatalf("digest missing algo prefix: %s", d)
		}
		if err := VerifyDigest(d, data); err != nil {
			t.Fatalf("VerifyDigest(%s): %v", algo, err)
		}
		if err := VerifyDigest(d, append(data, '!')); !uerr.IsCode(err, uerr.CodeIntegrity) {
			t.Fatalf("expected integrity error on mismatch, got %v", err)
		}
	}
	if _, _, err := ParseDigest("md5:0000"); err == nil {
		t.Fatal("expected unsupported algo rejection")
	}
	if _, _, err := ParseDigest("sha256:../../etc/passwd"); err == nil {
		t.Fatal("expected traversal digest rejection")
	}
}

func TestEnvelopeAEADAllCiphersAndTamperRejection(t *testing.T) {
	plaintext := []byte("sensitive application state protected by envelope AEAD")
	digestA, _ := DigestBytes(HashSHA256, plaintext)
	digestB, _ := DigestBytes(HashSHA256, []byte("different object"))

	masterKey := make([]byte, 32)
	_, _ = rand.Read(masterKey)

	for _, cipherName := range []string{CipherAES256GCM, CipherXChaCha20Poly1305} {
		// Passphrase (Argon2id) roundtrip
		ecPass, err := NewEnvelopeCipherWithPassphrase(cipherName, "correct-horse-battery-staple", nil)
		if err != nil {
			t.Fatalf("NewEnvelopeCipherWithPassphrase(%s): %v", cipherName, err)
		}
		ct, err := ecPass.Encrypt(digestA, plaintext)
		if err != nil {
			t.Fatalf("Encrypt(%s): %v", cipherName, err)
		}
		if !IsEncrypted(ct) {
			t.Fatalf("expected UREE envelope magic for %s", cipherName)
		}
		pt, err := ecPass.Decrypt(digestA, ct)
		if err != nil || string(pt) != string(plaintext) {
			t.Fatalf("Decrypt(%s) failed: err=%v", cipherName, err)
		}

		// Wrong AAD (swapping object digest) must fail!
		if _, err := ecPass.Decrypt(digestB, ct); !uerr.IsCode(err, uerr.CodeCrypto) {
			t.Fatalf("expected ERR_CRYPTO on AAD mismatch for %s, got %v", cipherName, err)
		}

		// Bit flip in ciphertext must fail!
		tampered := append([]byte(nil), ct...)
		tampered[len(tampered)-1] ^= 0x01
		if _, err := ecPass.Decrypt(digestA, tampered); !uerr.IsCode(err, uerr.CodeCrypto) {
			t.Fatalf("expected ERR_CRYPTO on bit-flipped ciphertext for %s, got %v", cipherName, err)
		}

		// Wrong passphrase must fail!
		ecWrong, _ := NewEnvelopeCipherWithPassphrase(cipherName, "wrong-passphrase", nil)
		if _, err := ecWrong.Decrypt(digestA, ct); !uerr.IsCode(err, uerr.CodeCrypto) {
			t.Fatalf("expected ERR_CRYPTO on wrong passphrase for %s, got %v", cipherName, err)
		}
		ecPass.Close()
		ecWrong.Close()

		// Raw 32-byte master key roundtrip
		ecRaw, err := NewEnvelopeCipherWithMasterKey(cipherName, masterKey)
		if err != nil {
			t.Fatalf("NewEnvelopeCipherWithMasterKey(%s): %v", cipherName, err)
		}
		ct2, err := ecRaw.Encrypt(digestA, plaintext)
		if err != nil {
			t.Fatalf("Encrypt raw(%s): %v", cipherName, err)
		}
		pt2, err := ecRaw.Decrypt(digestA, ct2)
		if err != nil || string(pt2) != string(plaintext) {
			t.Fatalf("Decrypt raw(%s): err=%v", cipherName, err)
		}
		ecRaw.Close()
	}
}

func TestEd25519SigningAndVerification(t *testing.T) {
	dir := t.TempDir()
	privPath, pubPath, fp, err := GenerateEd25519Keypair(dir)
	if err != nil {
		t.Fatalf("GenerateEd25519Keypair: %v", err)
	}
	if len(fp) != 32 {
		t.Fatalf("unexpected fingerprint length: %s", fp)
	}
	priv, err := LoadPrivateKey(privPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	pub, err := LoadPublicKey(pubPath)
	if err != nil {
		t.Fatalf("LoadPublicKey: %v", err)
	}
	manifest := []byte(`{"id":"chk-test","merkle_root":"sha256:abc"}`)
	sig := SignBytes(priv, manifest)
	sigPath := filepath.Join(dir, "manifest.sig")
	if err := SaveDetachedSignature(sigPath, sig); err != nil {
		t.Fatalf("SaveDetachedSignature: %v", err)
	}
	loadedSig, err := LoadDetachedSignature(sigPath)
	if err != nil {
		t.Fatalf("LoadDetachedSignature: %v", err)
	}
	if err := VerifySignature(pub, manifest, loadedSig); err != nil {
		t.Fatalf("VerifySignature valid failed: %v", err)
	}
	forged := []byte(`{"id":"chk-test","merkle_root":"sha256:def"}`)
	if err := VerifySignature(pub, forged, loadedSig); !uerr.IsCode(err, uerr.CodeSignature) {
		t.Fatalf("expected ERR_SIGNATURE on tampered manifest, got %v", err)
	}
}

func TestSecretScrubber(t *testing.T) {
	in := "Authorization: Bearer secret-tok-123 postgres://admin:s3cr3tpass@db:5432/prod password=hunter2"
	out := ScrubString(in)
	for _, secret := range []string{"secret-tok-123", "s3cr3tpass", "hunter2"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in scrubbed string: %s", secret, out)
		}
	}
	m := ScrubMap(map[string]any{
		"user":     "alice",
		"password": "top-secret-password",
		"nested":   map[string]any{"api_key": "sk-live-999", "note": "token=xyz123"},
	})
	if m["user"] != "alice" || m["password"] != Redacted {
		t.Fatalf("unexpected scrubbed map: %#v", m)
	}
	nested := m["nested"].(map[string]any)
	if nested["api_key"] != Redacted || strings.Contains(nested["note"].(string), "xyz123") {
		t.Fatalf("unexpected scrubbed nested map: %#v", nested)
	}
}
