package main

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Test vector from AWS docs: "Authenticating Requests: Using Query Parameters (AWS Signature Version 4)".
func TestSigV4PresignAWSVector(t *testing.T) {
	now := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	got := sigV4Presign("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"us-east-1", "GET", "https", "examplebucket.s3.amazonaws.com", "/test.txt", nil, 86400*time.Second, now)
	want := "https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256" +
		"&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request" +
		"&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host" +
		"&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got != want {
		t.Fatalf("presigned URL mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestPresignPathStyleEncoding(t *testing.T) {
	s := &S3{publicEndpoint: "http://localhost:9000", bucket: "tabsync", region: "us-east-1",
		accessKey: "ak", secretKey: "sk", now: func() time.Time { return time.Unix(1700000000, 0) }}
	u, err := s.PresignPut("users/u1/downloads/d1/my report é.pdf", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "http://localhost:9000/tabsync/users/u1/downloads/d1/my%20report%20%C3%A9.pdf?") {
		t.Errorf("unexpected path encoding: %s", u)
	}
	parsed, _ := url.Parse(u)
	if parsed.Query().Get("X-Amz-Signature") == "" || parsed.Query().Get("X-Amz-Expires") != "60" {
		t.Errorf("missing signature params: %s", u)
	}
	g, _ := s.PresignGet("k", "weird \"name\".pdf", time.Minute)
	if !strings.Contains(g, "response-content-disposition=attachment") {
		t.Errorf("GET url lacks content-disposition: %s", g)
	}
}