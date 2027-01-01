package main

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestB2Live(t *testing.T) {
	get := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	ep := get("B2_ENDPOINT")
	s := newS3(&Config{S3Endpoint: ep, S3PublicEndpoint: ep, S3Region: get("B2_REGION"),
		S3Bucket: get("B2_BUCKET"), S3AccessKey: get("B2_KEY_ID"), S3SecretKey: get("B2_APP_KEY")})
	t.Log("key id length:", len(s.accessKey), "app key length:", len(s.secretKey))
	u, err := s.PresignPut("signing-test.txt", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("PUT", u, strings.NewReader("hello"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	t.Log(res.Status, string(body))
}
