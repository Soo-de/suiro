package githubapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

const (
	// jwtBackdate puts iat in the past so a clock slightly ahead of GitHub's
	// still passes; exp stays under GitHub's 10-minute bound for the same reason.
	jwtBackdate = 60 * time.Second
	jwtLifetime = 10 * time.Minute
)

// appJWT builds the RS256 JWT that authenticates as the app: iat is
// now-60s, exp is iat+600s and iss is the issuer as a JSON string. The
// signature comes from s over the SHA-256 of "header.payload".
func appJWT(ctx context.Context, s Signer, issuer string, now time.Time) (string, error) {
	iat := now.Add(-jwtBackdate).Unix()
	claims, err := json.Marshal(struct {
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Iss string `json:"iss"`
	}{iat, iat + int64(jwtLifetime/time.Second), issuer})
	if err != nil {
		return "", fmt.Errorf("githubapp: encode JWT claims: %w", err)
	}
	enc := base64.RawURLEncoding
	input := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	sig, err := s.Sign(ctx, digest[:])
	if err != nil {
		return "", fmt.Errorf("githubapp: sign app JWT: %w", err)
	}
	return input + "." + enc.EncodeToString(sig), nil
}
