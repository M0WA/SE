package main

import (
	crand "crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// tokenBytes is the amount of randomness in a generated bearer token (256
// bits, hex-encoded to 64 characters) -- comfortably beyond brute-force
// range for a token checked over the network on every request.
const tokenBytes = 32

// ResolveToken returns the bearer token this server should require.
//
// If cfgToken is non-empty (an operator set LOCAL_MCP_AGENT_TOKEN
// explicitly), it is used as-is and generated is false.
//
// Otherwise, tokenFile is read for a previously generated token (so a
// restart reuses the same token rather than invalidating every already
// configured chat-side MCP server registration); if that file doesn't
// exist yet, a new random token is generated and persisted there
// (mode 0600) before being returned, with generated set to true so the
// caller knows to print it once.
func ResolveToken(cfgToken, tokenFile string) (token string, generated bool, err error) {
	if cfgToken != "" {
		return cfgToken, false, nil
	}
	if tokenFile == "" {
		return "", false, errors.New("no LOCAL_MCP_AGENT_TOKEN configured and no LOCAL_MCP_AGENT_TOKEN_FILE to generate/persist one into")
	}

	existing, err := os.ReadFile(tokenFile)
	if err == nil {
		if t := strings.TrimSpace(string(existing)); t != "" {
			return t, false, nil
		}
		// An empty token file is treated the same as a missing one below --
		// fall through to generate and overwrite it.
	} else if !os.IsNotExist(err) {
		return "", false, fmt.Errorf("reading token file %s: %w", tokenFile, err)
	}

	tok, err := generateToken()
	if err != nil {
		return "", false, fmt.Errorf("generating bearer token: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(tokenFile), 0o750); err != nil {
		return "", false, fmt.Errorf("creating directory for token file: %w", err)
	}
	if err := os.WriteFile(tokenFile, []byte(tok+"\n"), 0o600); err != nil {
		return "", false, fmt.Errorf("writing token file %s: %w", tokenFile, err)
	}
	return tok, true, nil
}

func generateToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := crand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CheckToken reports whether candidate matches want, in constant time with
// respect to candidate's content (an equal-length wrong guess takes the same
// time as a correct one). A length mismatch is still detectable by timing,
// same as any constant_time.Compare-based check -- an accepted tradeoff for
// a fixed-length hex token, not a weakness worth a padded/hashed comparison.
func CheckToken(want, candidate string) bool {
	if want == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(candidate)) == 1
}
