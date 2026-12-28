package main

import (
	"strings"
	"testing"
	"time"
)

func TestJWT(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	good := signJWT(secret, Claims{Sub: "u1", Email: "a@b.c", Iat: now.Unix(), Exp: now.Add(time.Minute).Unix()})

	if c, err := verifyJWT(secret, good, now); err != nil || c.Sub != "u1" || c.Email != "a@b.c" {
		t.Fatalf("valid token rejected: %v %+v", err, c)
	}
	if _, err := verifyJWT(secret, good, now.Add(2*time.Minute)); err == nil {
		t.Error("expired token accepted")
	}
	if _, err := verifyJWT([]byte("another-secret-another-secret-123"), good, now); err == nil {
		t.Error("token verified with the wrong secret")
	}
	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + b64.EncodeToString([]byte(`{"sub":"admin","exp":99999999999}`)) + "." + parts[2]
	if _, err := verifyJWT(secret, tampered, now); err == nil {
		t.Error("tampered payload accepted")
	}
	none := b64.EncodeToString([]byte(`{"alg":"none"}`)) + "." + parts[1] + "."
	if _, err := verifyJWT(secret, none, now); err == nil {
		t.Error("alg=none token accepted")
	}
	if _, err := verifyJWT(secret, "garbage", now); err == nil {
		t.Error("garbage accepted")
	}
}