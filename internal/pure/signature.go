package pure

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"os"
	"strings"
)

// SignatureOK checks an inbound call. hmac: lower-case hex HMAC-SHA256 of the raw body (a `sha256=` prefix is
// accepted); bearer: the Authorization header carries the secret. A missing secret refuses every call; nil is no header.
func SignatureOK(kind, envName string, header *string, raw []byte) bool {
	secret := os.Getenv(envName)
	if header == nil || secret == "" || *header == "" {
		return false
	}
	given := *header
	if kind == "bearer" {
		token, _ := strings.CutPrefix(given, "Bearer ")
		// Equal digests take the same time whatever the length of the token.
		a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(secret))
		return strings.HasPrefix(given, "Bearer ") && subtle.ConstantTimeCompare(a[:], b[:]) == 1
	}
	given, _ = strings.CutPrefix(given, "sha256=")
	sent, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(given)))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	return hmac.Equal(mac.Sum(nil), sent)
}
