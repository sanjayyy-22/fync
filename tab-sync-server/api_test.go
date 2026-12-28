package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 is an in-memory stand-in for MinIO/S3 (it does not verify signatures; s3_test.go covers those).
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("X-Amz-Signature") == "" {
		http.Error(w, "unsigned", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch r.Method {
	case http.MethodPut:
		if strings.Count(p, "/") == 1 { // PUT /bucket
			w.WriteHeader(http.StatusOK)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.objs[p] = b
		w.WriteHeader(http.StatusOK)
	case http.MethodHead:
		b, ok := f.objs[p]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", itoa(len(b)))
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		b, ok := f.objs[p]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodDelete:
		delete(f.objs, p)
		w.WriteHeader(http.StatusNoContent)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestAPIFlow(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	google := newTestSigner(t, "gk")
	jwks := newTLSFreeServer(t, google.jwksHandler())
	s3srv := &fakeS3{objs: map[string][]byte{}}
	s3http := newTLSFreeServer(t, s3srv)

	cfg := &Config{
		JWTSecret:        []byte("0123456789abcdef0123456789abcdef"),
		GoogleClientID:   "cid",
		GoogleJWKSURL:    jwks.URL,
		AllowedEmails:    map[string]bool{"me@example.com": true},
		S3Endpoint:       s3http.URL,
		S3PublicEndpoint: s3http.URL,
		S3Region:         "us-east-1",
		S3Bucket:         "tabsync",
		S3AccessKey:      "ak",
		S3SecretKey:      "sk",
		AccessTTL:        15 * time.Minute,
		RefreshTTL:       24 * time.Hour,
		RetentionDays:    7,
		MaxUploadBytes:   1 << 20,
	}
	store, err := openStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `TRUNCATE users CASCADE`); err != nil {
		t.Fatal(err)
	}
	app := newApp(cfg, store)
	srv := newTLSFreeServer(t, app.routes())

	call := func(method, path, token string, body any, out any) int {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rdr)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}

	// ---- auth ----
	var sess sessionResp
	signIn := func(email, nonce, bodyNonce string, aud string) int {
		tok := google.mint(t, idClaims(aud, email, nonce))
		return call("POST", "/auth/google", "", map[string]string{"id_token": tok, "nonce": bodyNonce}, &sess)
	}
	if c := signIn("me@example.com", "n1", "WRONG", "cid"); c != 401 {
		t.Errorf("nonce mismatch: want 401, got %d", c)
	}
	if c := signIn("me@example.com", "n1", "n1", "other-client"); c != 401 {
		t.Errorf("wrong audience: want 401, got %d", c)
	}
	if c := signIn("stranger@example.com", "n1", "n1", "cid"); c != 403 {
		t.Errorf("not in allow-list: want 403, got %d", c)
	}
	if c := signIn("me@example.com", "n1", "n1", "cid"); c != 200 || sess.AccessToken == "" || sess.RefreshToken == "" {
		t.Fatalf("sign-in failed: %d %+v", c, sess)
	}
	if c := call("GET", "/devices", "", nil, nil); c != 401 {
		t.Errorf("no token: want 401, got %d", c)
	}

	oldRefresh := sess.RefreshToken
	var sess2 sessionResp
	if c := call("POST", "/auth/refresh", "", map[string]string{"refresh_token": oldRefresh}, &sess2); c != 200 || sess2.RefreshToken == oldRefresh {
		t.Fatalf("refresh failed: %d", c)
	}
	if c := call("POST", "/auth/refresh", "", map[string]string{"refresh_token": oldRefresh}, nil); c != 401 {
		t.Errorf("refresh token reuse: want 401, got %d", c)
	}
	tok := sess2.AccessToken

	// ---- live events ----
	evCtx, cancelEv := context.WithCancel(ctx)
	defer cancelEv()
	evReq, _ := http.NewRequestWithContext(evCtx, "GET", srv.URL+"/events", nil)
	evReq.Header.Set("Authorization", "Bearer "+tok)
	evResp, err := http.DefaultClient.Do(evReq)
	if err != nil {
		t.Fatal(err)
	}
	defer evResp.Body.Close()
	lines := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(evResp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	waitFor := func(want string) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream closed while waiting for %q", want)
				}
				if l == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for %q", want)
			}
		}
	}
	waitFor("retry: 3000")

	// ---- devices ----
	tabs := []map[string]string{
		{"title": "Example", "url": "https://example.com/a"},
		{"title": "Settings", "url": "chrome://settings"}, // must be dropped
		{"title": "JS", "url": "javascript:alert(1)"},     // must be dropped
	}
	if c := call("PUT", "/devices/laptop-1234", tok, map[string]any{"name": "Work laptop", "platform": "Linux", "tabs": tabs}, nil); c != 204 {
		t.Fatalf("put device: %d", c)
	}
	waitFor("event: devices")
	var devs struct {
		Devices []Device `json:"devices"`
	}
	call("GET", "/devices", tok, nil, &devs)
	if len(devs.Devices) != 1 || devs.Devices[0].Name != "Work laptop" {
		t.Fatalf("unexpected devices: %+v", devs.Devices)
	}
	var gotTabs []tab
	_ = json.Unmarshal(devs.Devices[0].Tabs, &gotTabs)
	if len(gotTabs) != 1 || gotTabs[0].URL != "https://example.com/a" {
		t.Errorf("tab sanitising failed: %+v", gotTabs)
	}
	if c := call("PUT", "/devices/x", tok, map[string]any{"name": "bad id"}, nil); c != 400 {
		t.Errorf("short device id: want 400, got %d", c)
	}

	// ---- downloads ----
	var created struct {
		Download  Download `json:"download"`
		UploadURL string   `json:"upload_url"`
	}
	req := map[string]any{"device_id": "laptop-1234", "device_name": "Work laptop", "name": `C:\Users\me\report.pdf`, "size": 5, "mime": "application/pdf"}
	if c := call("POST", "/downloads", tok, req, &created); c != 201 {
		t.Fatalf("create download: %d", c)
	}
	waitFor("event: downloads")
	d := created.Download
	if d.Name != "report.pdf" || d.Status != "uploading" {
		t.Errorf("unexpected download: %+v", d)
	}
	if c := call("PATCH", "/downloads/"+d.ID, tok, map[string]any{"status": "ready"}, nil); c != 409 {
		t.Errorf("ready before upload: want 409, got %d", c)
	}
	var prog Download
	if c := call("PATCH", "/downloads/"+d.ID, tok, map[string]any{"progress": 40}, &prog); c != 200 || prog.Progress != 40 {
		t.Errorf("progress update: %d %+v", c, prog)
	}

	putReq, _ := http.NewRequest("PUT", created.UploadURL, strings.NewReader("hello"))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("upload to presigned URL failed: %v %v", err, putResp)
	}
	var ready Download
	if c := call("PATCH", "/downloads/"+d.ID, tok, map[string]any{"status": "ready"}, &ready); c != 200 || ready.Status != "ready" || ready.Size != 5 {
		t.Fatalf("mark ready: %d %+v", c, ready)
	}
	if c := call("PATCH", "/downloads/"+d.ID, tok, map[string]any{"status": "ready"}, nil); c != 409 {
		t.Errorf("second ready: want 409, got %d", c)
	}

	var urlResp struct {
		URL string `json:"url"`
	}
	if c := call("GET", "/downloads/"+d.ID+"/url", tok, nil, &urlResp); c != 200 || !strings.Contains(urlResp.URL, "response-content-disposition") {
		t.Fatalf("download url: %d %+v", c, urlResp)
	}
	getResp, err := http.Get(urlResp.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if string(body) != "hello" {
		t.Errorf("downloaded body = %q", body)
	}

	req["size"] = 2 << 20
	if c := call("POST", "/downloads", tok, req, nil); c != 413 {
		t.Errorf("oversize: want 413, got %d", c)
	}

	// Another user must not see or touch this user's data.
	var other sessionResp
	app.cfg.AllowedEmails["other@example.com"] = true
	otherTok := google.mint(t, idClaims("cid", "other@example.com", "n2"))
	call("POST", "/auth/google", "", map[string]string{"id_token": otherTok, "nonce": "n2"}, &other)
	var otherList struct {
		Downloads []Download `json:"downloads"`
	}
	call("GET", "/downloads", other.AccessToken, nil, &otherList)
	if len(otherList.Downloads) != 0 {
		t.Errorf("isolation broken: other user sees %d downloads", len(otherList.Downloads))
	}
	if c := call("DELETE", "/downloads/"+d.ID, other.AccessToken, nil, nil); c != 404 {
		t.Errorf("cross-user delete: want 404, got %d", c)
	}

	// ---- expiry cleanup ----
	var second struct {
		Download  Download `json:"download"`
		UploadURL string   `json:"upload_url"`
	}
	req["size"] = 3
	call("POST", "/downloads", tok, req, &second)
	pr, _ := http.NewRequest("PUT", second.UploadURL, strings.NewReader("abc"))
	if r, err := http.DefaultClient.Do(pr); err != nil || r.StatusCode != 200 {
		t.Fatal("second upload failed")
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE downloads SET expires_at = now() - interval '1 minute' WHERE id = $1`, second.Download.ID); err != nil {
		t.Fatal(err)
	}
	app.cleanupOnce(ctx)
	var after struct {
		Downloads []Download `json:"downloads"`
	}
	call("GET", "/downloads", tok, nil, &after)
	for _, x := range after.Downloads {
		if x.ID == second.Download.ID {
			t.Error("expired download was not removed from the database")
		}
	}
	s3srv.mu.Lock()
	for p := range s3srv.objs {
		if strings.Contains(p, second.Download.ID) {
			t.Error("expired object was not removed from storage")
		}
	}
	s3srv.mu.Unlock()

	// ---- delete ----
	if c := call("DELETE", "/downloads/"+d.ID, tok, nil, nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
	s3srv.mu.Lock()
	if len(s3srv.objs) != 0 {
		t.Errorf("storage not empty after delete: %v", s3srv.objs)
	}
	s3srv.mu.Unlock()
	if c := call("DELETE", "/devices/laptop-1234", tok, nil, nil); c != 204 {
		t.Errorf("delete device: %d", c)
	}
	if c := call("POST", "/auth/logout", "", map[string]string{"refresh_token": sess2.RefreshToken}, nil); c != 204 {
		t.Errorf("logout: %d", c)
	}
	if c := call("POST", "/auth/refresh", "", map[string]string{"refresh_token": sess2.RefreshToken}, nil); c != 401 {
		t.Errorf("refresh after logout: want 401, got %d", c)
	}
}