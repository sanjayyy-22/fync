package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

type Claims struct {
	Sub   string `json:"sub"` // our internal user id
	Email string `json:"email"`
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
}

const jwtHeader = `{"alg":"HS256","typ":"JWT"}`

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

func signJWT(secret []byte, c Claims) string {
	payload, _ := json.Marshal(c)
	input := b64.EncodeToString([]byte(jwtHeader)) + "." + b64.EncodeToString(payload)
	return input + "." + b64.EncodeToString(hmacSHA256(secret, []byte(input)))
}

func verifyJWT(secret []byte, token string, now time.Time) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed token")
	}
	hdrBytes, err := b64.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("malformed token")
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if json.Unmarshal(hdrBytes, &hdr) != nil || hdr.Alg != "HS256" {
		return nil, errors.New("unsupported algorithm") // also rejects alg=none
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, hmacSHA256(secret, []byte(parts[0]+"."+parts[1]))) {
		return nil, errors.New("invalid signature")
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed token")
	}
	var c Claims
	if json.Unmarshal(payload, &c) != nil || c.Sub == "" {
		return nil, errors.New("malformed claims")
	}
	if c.Exp <= now.Unix() {
		return nil, errors.New("token expired")
	}
	return &c, nil
}