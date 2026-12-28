package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"
)

// testSigner plays the role of Google: it owns an RSA key, serves a JWKS and mints ID tokens.
type testSigner struct {
	key *rsa.PrivateKey
	kid string
}

func newTestSigner(t *testing.T, kid string) *testSigner {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &testSigner{key: k, kid: kid}
}

func (s *testSigner) jwksHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": s.kid, "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": b64.EncodeToString(s.key.N.Bytes()),
			"e": b64.EncodeToString(big.NewInt(int64(s.key.E)).Bytes()),
		}}})
	})
}

func (s *testSigner) mint(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.kid})
	pl, _ := json.Marshal(claims)
	input := b64.EncodeToString(hdr) + "." + b64.EncodeToString(pl)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + b64.EncodeToString(sig)
}

func idClaims(aud, email, nonce string) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": "https://accounts.google.com", "aud": aud, "sub": "google-sub-" + strings.ToLower(email),
		"email": email, "email_verified": true, "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
}

func TestGoogleVerify(t *testing.T) {
	signer := newTestSigner(t, "k1")
	srv := newTLSFreeServer(t, signer.jwksHandler())
	g := newGoogleVerifier("my-client-id", srv.URL)
	ctx := context.Background()

	id, err := g.Verify(ctx, signer.mint(t, idClaims("my-client-id", "Me@Example.com", "n1")))
	if err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if id.Email != "me@example.com" || id.Sub != "google-sub-me@example.com" || id.Nonce != "n1" {
		t.Errorf("unexpected identity: %+v", id)
	}

	bad := map[string]func(m map[string]any){
		"wrong audience":   func(m map[string]any) { m["aud"] = "someone-else" },
		"wrong issuer":     func(m map[string]any) { m["iss"] = "https://evil.example" },
		"expired":          func(m map[string]any) { m["exp"] = time.Now().Add(-time.Hour).Unix() },
		"unverified email": func(m map[string]any) { m["email_verified"] = false },
		"missing sub":      func(m map[string]any) { m["sub"] = "" },
	}
	for name, mutate := range bad {
		c := idClaims("my-client-id", "me@example.com", "n1")
		mutate(c)
		if _, err := g.Verify(ctx, signer.mint(t, c)); err == nil {
			t.Errorf("%s: token accepted", name)
		}
	}

	// Signed by a key Google doesn't publish.
	rogue := newTestSigner(t, "k1")
	if _, err := g.Verify(ctx, rogue.mint(t, idClaims("my-client-id", "me@example.com", "n1"))); err == nil {
		t.Error("token signed with an unknown key accepted")
	}
	// Payload swapped after signing.
	good := signer.mint(t, idClaims("my-client-id", "me@example.com", "n1"))
	parts := strings.Split(good, ".")
	forged := parts[0] + "." + b64.EncodeToString([]byte(`{"iss":"accounts.google.com","aud":"my-client-id","sub":"x","email":"admin@example.com","email_verified":true,"exp":99999999999}`)) + "." + parts[2]
	if _, err := g.Verify(ctx, forged); err == nil {
		t.Error("forged payload accepted")
	}
}