// Package auth validates Keycloak access tokens.
//
// The browser logs in with Keycloak (OpenID Connect, authorization code + PKCE) and sends the
// access token as a Bearer header, or as ?token= on the WebSocket URL because browsers cannot set
// headers on a WebSocket handshake. Tokens are checked locally against Keycloak's published
// signing keys (JWKS, refreshed in the background), so there is no call to Keycloak per request.
//
// The seed version of this service signed tokens itself with one shared secret (HS256). Here the
// service never sees a password or a signing key; it only verifies RS256 signatures.
package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

// Claims are the parts of a Keycloak access token this service uses.
type Claims struct {
	PreferredUsername string `json:"preferred_username"`
	Email             string `json:"email"`
	jwt.RegisteredClaims
}

type Verifier struct {
	keyFunc  jwt.Keyfunc
	issuer   string
	audience string
}

// NewJWKSVerifier fetches signing keys from jwksURL and keeps them fresh (handles key rotation).
func NewJWKSVerifier(ctx context.Context, jwksURL, issuer, audience string) (*Verifier, error) {
	kf, err := keyfunc.NewDefaultCtx(ctx, []string{jwksURL})
	if err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	return &Verifier{keyFunc: kf.Keyfunc, issuer: issuer, audience: audience}, nil
}

// NewStaticVerifier verifies against fixed keys; used in tests.
func NewStaticVerifier(keyFunc jwt.Keyfunc, issuer, audience string) *Verifier {
	return &Verifier{keyFunc: keyFunc, issuer: issuer, audience: audience}
}

var ErrInvalidToken = errors.New("invalid token")

func (v *Verifier) Verify(token string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, v.keyFunc,
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(10_000_000_000), // 10 s clock skew
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("%w: missing sub", ErrInvalidToken)
	}
	return claims, nil
}
