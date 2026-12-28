package main

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GoogleVerifier validates Google-issued OpenID Connect ID tokens (RS256) against Google's JWKS.
type GoogleVerifier struct {
	clientID string
	jwksURL  string
	client   *http.Client
	now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	expiresAt time.Time
	lastFetch time.Time
}

type GoogleIdentity struct {
	Sub   string
	Email string
	Nonce string
}

func newGoogleVerifier(clientID, jwksURL string) *GoogleVerifier {
	return &GoogleVerifier{
		clientID: clientID,
		jwksURL:  jwksURL,
		client:   &http.Client{Timeout: 10 * time.Second},
		now:      time.Now,
	}
}

var maxAgeRe = regexp.MustCompile(`max-age=(\d+)`)

func (g *GoogleVerifier) fetchLocked(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.jwksURL, nil)
	if err != nil {
		return err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetching Google keys: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching Google keys: HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return fmt.Errorf("parsing Google keys: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := b64.DecodeString(k.N)
		e, err2 := b64.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	ttl := time.Hour
	if m := maxAgeRe.FindStringSubmatch(resp.Header.Get("Cache-Control")); m != nil {
		if secs, err := strconv.Atoi(m[1]); err == nil && secs > 0 {
			ttl = time.Duration(secs) * time.Second
		}
	}
	now := g.now()
	g.keys, g.lastFetch, g.expiresAt = keys, now, now.Add(ttl)
	return nil
}

func (g *GoogleVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if k, ok := g.keys[kid]; ok && now.Before(g.expiresAt) {
		return k, nil
	}
	// Refetch, but rate-limited so a bogus "kid" can't make us hammer Google.
	if g.keys != nil && now.Sub(g.lastFetch) < 30*time.Second {
		if k, ok := g.keys[kid]; ok {
			return k, nil
		}
		return nil, errors.New("unknown signing key")
	}
	if err := g.fetchLocked(ctx); err != nil {
		return nil, err
	}
	if k, ok := g.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown signing key")
}

func (g *GoogleVerifier) Verify(ctx context.Context, idToken string) (*GoogleIdentity, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed ID token")
	}
	hdrBytes, err := b64.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("malformed ID token")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if json.Unmarshal(hdrBytes, &hdr) != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return nil, errors.New("unsupported ID token header")
	}
	key, err := g.key(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("malformed ID token")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, errors.New("invalid ID token signature")
	}

	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed ID token")
	}
	var c struct {
		Iss           string `json:"iss"`
		Aud           string `json:"aud"`
		Exp           int64  `json:"exp"`
		Iat           int64  `json:"iat"`
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Nonce         string `json:"nonce"`
	}
	if json.Unmarshal(payload, &c) != nil {
		return nil, errors.New("malformed ID token claims")
	}

	now := g.now()
	const leeway = 60 * time.Second
	switch {
	case c.Iss != "https://accounts.google.com" && c.Iss != "accounts.google.com":
		return nil, errors.New("wrong token issuer")
	case c.Aud != g.clientID:
		return nil, errors.New("token was issued for a different client")
	case now.After(time.Unix(c.Exp, 0).Add(leeway)):
		return nil, errors.New("ID token expired")
	case time.Unix(c.Iat, 0).After(now.Add(5 * time.Minute)):
		return nil, errors.New("ID token issued in the future")
	case c.Sub == "" || c.Email == "":
		return nil, errors.New("ID token is missing sub or email")
	case !c.EmailVerified:
		return nil, errors.New("Google email is not verified")
	}
	return &GoogleIdentity{Sub: c.Sub, Email: strings.ToLower(c.Email), Nonce: c.Nonce}, nil
}