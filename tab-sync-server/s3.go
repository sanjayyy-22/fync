package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Minimal S3 client: SigV4 query-string presigning plus the three server-side calls we need
// (HEAD object, DELETE object, create bucket). Works with MinIO, Cloudflare R2, Backblaze B2, AWS S3.
// Path-style addressing: {endpoint}/{bucket}/{key}.

type S3 struct {
	endpoint, publicEndpoint string
	region, bucket           string
	accessKey, secretKey     string
	client                   *http.Client
	now                      func() time.Time
}

func newS3(c *Config) *S3 {
	log.Printf("s3 debug: endpoint=%q public=%q region=%q bucket=%q keyIDLen=%d secretLen=%d secretHasSpace=%t",
		c.S3Endpoint, c.S3PublicEndpoint, c.S3Region, c.S3Bucket,
		len(c.S3AccessKey), len(c.S3SecretKey), strings.ContainsAny(c.S3SecretKey, " \t\r\n\"'"))

	s := &S3{
		endpoint:       c.S3Endpoint,
		publicEndpoint: c.S3PublicEndpoint,
		region:         c.S3Region,
		bucket:         c.S3Bucket,
		accessKey:      c.S3AccessKey,
		secretKey:      c.S3SecretKey,
		client:         &http.Client{Timeout: 30 * time.Second},
		now:            time.Now,
	}
	go func() {
		res, err := s.do(context.Background(), http.MethodGet, "signing-check")
		if err != nil {
			log.Printf("s3 debug: get err=%v", err)
			return
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		var e struct{ Code, Message string }
		_ = xml.Unmarshal(body, &e)
		log.Printf("s3 debug: get status=%d code=%q message=%q", res.StatusCode, e.Code, e.Message)
	}()
	return s
}

func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9',
			ch == '-', ch == '_', ch == '.', ch == '~':
			b.WriteByte(ch)
		case ch == '/' && !encodeSlash:
			b.WriteByte(ch)
		default:
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func canonicalQueryString(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

// sigV4Presign builds a presigned URL (AWS Signature V4, query-string auth, UNSIGNED-PAYLOAD).
// rawPath is the un-encoded object path, e.g. "/bucket/some key.pdf".
func sigV4Presign(accessKey, secretKey, region, method, scheme, host, rawPath string,
	extra url.Values, expires time.Duration, now time.Time) string {

	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	scope := date + "/" + region + "/s3/aws4_request"

	q := url.Values{}
	for k, vs := range extra {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", accessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(int(expires.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")

	canonicalQuery := canonicalQueryString(q)
	canonicalURI := uriEncode(rawPath, false)
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		canonicalQuery,
		"host:" + host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")

	hash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(hash[:])

	kDate := hmacSHA256([]byte("AWS4"+secretKey), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte("s3"))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	return scheme + "://" + host + canonicalURI + "?" + canonicalQuery + "&X-Amz-Signature=" + signature
}

func (s *S3) objectPath(key string) string {
	if key == "" {
		return "/" + s.bucket
	}
	return "/" + s.bucket + "/" + key
}

func (s *S3) presign(base, method, key string, ttl time.Duration, extra url.Values) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("bad S3 endpoint %q", base)
	}
	return sigV4Presign(s.accessKey, s.secretKey, s.region, method, u.Scheme, u.Host,
		s.objectPath(key), extra, ttl, s.now()), nil
}

// PresignPut returns a URL the client can PUT the file bytes to.
func (s *S3) PresignPut(key string, ttl time.Duration) (string, error) {
	return s.presign(s.publicEndpoint, http.MethodPut, key, ttl, nil)
}

// PresignGet returns a URL the client can GET; the file is served as an attachment named `filename`.
func (s *S3) PresignGet(key, filename string, ttl time.Duration) (string, error) {
	extra := url.Values{"response-content-disposition": {contentDisposition(filename)}}
	return s.presign(s.publicEndpoint, http.MethodGet, key, ttl, extra)
}

func contentDisposition(name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return `attachment; filename="` + ascii + `"; filename*=UTF-8''` + uriEncode(name, true)
}

func (s *S3) do(ctx context.Context, method, key string) (*http.Response, error) {
	u, err := s.presign(s.endpoint, method, key, 5*time.Minute, nil)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	return s.client.Do(req)
}

// Head returns the object's size, or exists=false if it isn't there.
func (s *S3) Head(ctx context.Context, key string) (size int64, exists bool, err error) {
	resp, err := s.do(ctx, http.MethodHead, key)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.ContentLength, true, nil
	case http.StatusNotFound:
		return 0, false, nil
	}
	return 0, false, fmt.Errorf("S3 HEAD: HTTP %d", resp.StatusCode)
}

// Delete removes an object; a missing object counts as success.
func (s *S3) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, http.MethodDelete, key)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("S3 DELETE: HTTP %d", resp.StatusCode)
}

// EnsureBucket creates the bucket if it doesn't exist (already-exists counts as success).
func (s *S3) EnsureBucket(ctx context.Context) error {
	resp, err := s.do(ctx, http.MethodPut, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusConflict {
		return nil
	}
	return fmt.Errorf("S3 create bucket: HTTP %d", resp.StatusCode)
}
