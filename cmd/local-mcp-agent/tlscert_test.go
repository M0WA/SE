package main

import (
	crand "crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveTLSConfigGeneratesAndReuses(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{TLSStateDir: dir}

	tlsCfg1, err := ResolveTLSConfig(cfg)
	if err != nil {
		t.Fatalf("ResolveTLSConfig (first run): %v", err)
	}
	if len(tlsCfg1.Certificates) != 1 {
		t.Fatalf("expected exactly one certificate, got %d", len(tlsCfg1.Certificates))
	}

	for _, name := range []string{"cert.pem", "key.pem"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Size() == 0 {
			t.Errorf("%s is empty", name)
		}
	}
	keyInfo, err := os.Stat(filepath.Join(dir, "key.pem"))
	if err != nil {
		t.Fatalf("stat key.pem: %v", err)
	}
	if perm := keyInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("key.pem mode = %o, want 0600", perm)
	}

	tlsCfg2, err := ResolveTLSConfig(cfg)
	if err != nil {
		t.Fatalf("ResolveTLSConfig (second run): %v", err)
	}
	if string(tlsCfg1.Certificates[0].Certificate[0]) != string(tlsCfg2.Certificates[0].Certificate[0]) {
		t.Error("certificate changed across runs -- fingerprint is not stable")
	}
}

func TestResolveTLSConfigOperatorSupplied(t *testing.T) {
	dir := t.TempDir()
	certPEM, keyPEM, err := generateSelfSignedCert()
	if err != nil {
		t.Fatalf("generateSelfSignedCert: %v", err)
	}
	certPath := filepath.Join(dir, "op-cert.pem")
	keyPath := filepath.Join(dir, "op-key.pem")
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		t.Fatalf("writing cert: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("writing key: %v", err)
	}

	cfg := Config{TLSCertFile: certPath, TLSKeyFile: keyPath, TLSStateDir: filepath.Join(dir, "unused")}
	tlsCfg, err := ResolveTLSConfig(cfg)
	if err != nil {
		t.Fatalf("ResolveTLSConfig: %v", err)
	}
	if len(tlsCfg.Certificates) != 1 {
		t.Fatalf("expected one certificate, got %d", len(tlsCfg.Certificates))
	}
	if _, err := os.Stat(filepath.Join(dir, "unused")); err == nil {
		t.Error("expected no auto-generated state dir when an operator cert/key is supplied")
	}
}

func TestResolveTLSConfigOperatorSuppliedBadPath(t *testing.T) {
	_, err := ResolveTLSConfig(Config{TLSCertFile: "/no/such/cert.pem", TLSKeyFile: "/no/such/key.pem"})
	if err == nil {
		t.Fatal("expected error for nonexistent cert/key paths")
	}
}

func TestResolveTLSConfigNoStateDir(t *testing.T) {
	_, err := ResolveTLSConfig(Config{})
	if err == nil {
		t.Fatal("expected error with no cert/key and no state dir")
	}
}

// failingReader (defined in token_test.go) forces crypto/rand-backed
// generation to fail deterministically -- crypto/rand's Reader is a plain
// package variable, swappable for the duration of a test.

func TestGenerateSelfSignedCertRandFailure(t *testing.T) {
	orig := crand.Reader
	crand.Reader = failingReader{}
	defer func() { crand.Reader = orig }()

	if _, _, err := generateSelfSignedCert(); err == nil {
		t.Fatal("expected an error when crypto/rand fails")
	}
}

func TestResolveTLSConfigGenerateFailurePropagates(t *testing.T) {
	orig := crand.Reader
	crand.Reader = failingReader{}
	defer func() { crand.Reader = orig }()

	if _, err := ResolveTLSConfig(Config{TLSStateDir: t.TempDir()}); err == nil {
		t.Fatal("expected ResolveTLSConfig to propagate a cert-generation failure")
	}
}

func TestResolveTLSConfigCorruptExisting(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), []byte("not a cert"), 0o644); err != nil {
		t.Fatalf("writing corrupt cert: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), []byte("not a key"), 0o600); err != nil {
		t.Fatalf("writing corrupt key: %v", err)
	}

	_, err := ResolveTLSConfig(Config{TLSStateDir: dir})
	if err == nil {
		t.Fatal("expected error loading a corrupt existing cert/key pair, not a silent regenerate")
	}
}
