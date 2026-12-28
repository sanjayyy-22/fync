package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type App struct {
	cfg    *Config
	store  *Store
	google *GoogleVerifier
	s3     *S3
	hub    *Hub
	now    func() time.Time
}

func newApp(cfg *Config, store *Store) *App {
	return &App{
		cfg:    cfg,
		store:  store,
		google: newGoogleVerifier(cfg.GoogleClientID, cfg.GoogleJWKSURL),
		s3:     newS3(cfg),
		hub:    newHub(),
		now:    time.Now,
	}
}

const maxTabs = 200

var (
	deviceIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	uuidRe     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type authedHandler func(http.ResponseWriter, *http.Request, *Claims)

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.handleHealth)

	mux.HandleFunc("POST /auth/google", a.handleGoogleAuth)
	mux.HandleFunc("POST /auth/refresh", a.handleRefresh)
	mux.HandleFunc("POST /auth/logout", a.handleLogout)

	mux.HandleFunc("GET /devices", a.auth(a.handleListDevices))
	mux.HandleFunc("PUT /devices/{id}", a.auth(a.handlePutDevice))
	mux.HandleFunc("DELETE /devices/{id}", a.auth(a.handleDeleteDevice))

	mux.HandleFunc("GET /downloads", a.auth(a.handleListDownloads))
	mux.HandleFunc("POST /downloads", a.auth(a.handleCreateDownload))
	mux.HandleFunc("PATCH /downloads/{id}", a.auth(a.handlePatchDownload))
	mux.HandleFunc("GET /downloads/{id}/url", a.auth(a.handleDownloadURL))
	mux.HandleFunc("DELETE /downloads/{id}", a.auth(a.handleDeleteDownload))

	mux.HandleFunc("GET /events", a.auth(a.handleEvents))
	return a.cors(a.logging(mux))
}

// ---------- middleware ----------

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (a *App) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))
	})
}

func (a *App) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && a.cfg.AllowedOrigin != "" && (a.cfg.AllowedOrigin == "*" || origin == a.cfg.AllowedOrigin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Access-Control-Max-Age", "600")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) auth(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		c, err := verifyJWT(a.cfg.JWTSecret, tok, a.now())
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		h(w, r, c)
	}
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func truncRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func safeFilename(name string) string {
	name = clean(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = truncRunes(strings.TrimSpace(name), 200)
	if name == "" || name == "." || name == ".." {
		return "download"
	}
	return name
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func newRefreshToken() (plain, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	plain = b64.EncodeToString(b)
	return plain, hashToken(plain)
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := a.store.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---------- auth ----------

type sessionResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	User         *User  `json:"user"`
}

func (a *App) emailAllowed(email string) bool {
	return len(a.cfg.AllowedEmails) == 0 || a.cfg.AllowedEmails[strings.ToLower(email)]
}

func (a *App) accessToken(u *User) (string, int) {
	now := a.now()
	tok := signJWT(a.cfg.JWTSecret, Claims{
		Sub: u.ID, Email: u.Email, Iat: now.Unix(), Exp: now.Add(a.cfg.AccessTTL).Unix(),
	})
	return tok, int(a.cfg.AccessTTL.Seconds())
}

func (a *App) handleGoogleAuth(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDToken string `json:"id_token"`
		Nonce   string `json:"nonce"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.IDToken == "" || req.Nonce == "" {
		writeErr(w, http.StatusBadRequest, "id_token and nonce are required")
		return
	}
	ident, err := a.google.Verify(r.Context(), req.IDToken)
	if err != nil {
		log.Printf("google verify failed: %v", err)
		writeErr(w, http.StatusUnauthorized, "Google sign-in could not be verified")
		return
	}
	if ident.Nonce != req.Nonce {
		writeErr(w, http.StatusUnauthorized, "nonce mismatch")
		return
	}
	if !a.emailAllowed(ident.Email) {
		writeErr(w, http.StatusForbidden, "this Google account is not allowed on this server")
		return
	}
	user, err := a.store.UpsertUser(r.Context(), ident.Sub, ident.Email)
	if err != nil {
		serverErr(w, err)
		return
	}
	refresh, hash := newRefreshToken()
	if err := a.store.CreateRefresh(r.Context(), user.ID, hash, a.now().Add(a.cfg.RefreshTTL)); err != nil {
		serverErr(w, err)
		return
	}
	access, expires := a.accessToken(user)
	writeJSON(w, http.StatusOK, sessionResp{AccessToken: access, RefreshToken: refresh, ExpiresIn: expires, User: user})
}

func (a *App) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !readJSON(w, r, &req) || req.RefreshToken == "" {
		if req.RefreshToken == "" {
			writeErr(w, http.StatusBadRequest, "refresh_token is required")
		}
		return
	}
	refresh, hash := newRefreshToken()
	uid, err := a.store.RotateRefresh(r.Context(), hashToken(req.RefreshToken), hash, a.now().Add(a.cfg.RefreshTTL))
	if errors.Is(err, ErrInvalidToken) {
		writeErr(w, http.StatusUnauthorized, "refresh token is invalid, expired or already used")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	user, err := a.store.GetUser(r.Context(), uid)
	if err != nil {
		serverErr(w, err)
		return
	}
	if !a.emailAllowed(user.Email) { // allow-list changes take effect at the next refresh
		_ = a.store.RevokeRefresh(r.Context(), hash)
		writeErr(w, http.StatusForbidden, "this Google account is not allowed on this server")
		return
	}
	access, expires := a.accessToken(user)
	writeJSON(w, http.StatusOK, sessionResp{AccessToken: access, RefreshToken: refresh, ExpiresIn: expires, User: user})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.RefreshToken != "" {
		_ = a.store.RevokeRefresh(r.Context(), hashToken(req.RefreshToken))
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- devices ----------

type tab struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

func sanitizeTabs(in []tab) []tab {
	out := make([]tab, 0, len(in))
	for _, t := range in {
		if len(out) >= maxTabs {
			break
		}
		u, err := url.Parse(t.URL)
		if err != nil || len(t.URL) > 2000 || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		title := truncRunes(clean(t.Title), 300)
		if title == "" {
			title = t.URL
		}
		out = append(out, tab{Title: title, URL: t.URL})
	}
	return out
}

func (a *App) handleListDevices(w http.ResponseWriter, r *http.Request, c *Claims) {
	devices, err := a.store.ListDevices(r.Context(), c.Sub)
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (a *App) handlePutDevice(w http.ResponseWriter, r *http.Request, c *Claims) {
	id := r.PathValue("id")
	if !deviceIDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "invalid device id")
		return
	}
	var req struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
		Tabs     []tab  `json:"tabs"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := truncRunes(strings.TrimSpace(clean(req.Name)), 60)
	if name == "" {
		name = "Unknown device"
	}
	tabs, _ := json.Marshal(sanitizeTabs(req.Tabs))
	err := a.store.PutDevice(r.Context(), c.Sub, Device{
		ID: id, Name: name, Platform: truncRunes(clean(req.Platform), 40), Tabs: tabs,
	})
	if err != nil {
		serverErr(w, err)
		return
	}
	a.hub.Publish(c.Sub, "devices")
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleDeleteDevice(w http.ResponseWriter, r *http.Request, c *Claims) {
	id := r.PathValue("id")
	if !deviceIDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "invalid device id")
		return
	}
	if err := a.store.DeleteDevice(r.Context(), c.Sub, id); err != nil {
		serverErr(w, err)
		return
	}
	a.hub.Publish(c.Sub, "devices")
	w.WriteHeader(http.StatusNoContent)
}

// ---------- downloads ----------

func (a *App) handleListDownloads(w http.ResponseWriter, r *http.Request, c *Claims) {
	limit := 30
	if v := r.URL.Query().Get("limit"); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	list, err := a.store.ListDownloads(r.Context(), c.Sub, limit)
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"downloads": list})
}

func (a *App) handleCreateDownload(w http.ResponseWriter, r *http.Request, c *Claims) {
	var req struct {
		DeviceID   string `json:"device_id"`
		DeviceName string `json:"device_name"`
		Name       string `json:"name"`
		Size       int64  `json:"size"`
		Mime       string `json:"mime"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !deviceIDRe.MatchString(req.DeviceID) {
		writeErr(w, http.StatusBadRequest, "invalid device_id")
		return
	}
	if req.Size < 0 || req.Size > a.cfg.MaxUploadBytes {
		writeErr(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("file too large (limit %d MB)", a.cfg.MaxUploadBytes/1024/1024))
		return
	}
	deviceName := truncRunes(strings.TrimSpace(clean(req.DeviceName)), 60)
	if deviceName == "" {
		deviceName = "Unknown device"
	}
	id := newUUID()
	name := safeFilename(req.Name)
	d := &Download{
		ID:         id,
		UserID:     c.Sub,
		DeviceID:   req.DeviceID,
		DeviceName: deviceName,
		Name:       name,
		Size:       req.Size,
		Mime:       truncRunes(clean(req.Mime), 100),
		StorageKey: fmt.Sprintf("users/%s/downloads/%s/%s", c.Sub, id, name),
		Status:     "uploading",
		ExpiresAt:  a.now().Add(time.Duration(a.cfg.RetentionDays) * 24 * time.Hour),
	}
	if err := a.store.CreateDownload(r.Context(), d); err != nil {
		serverErr(w, err)
		return
	}
	uploadURL, err := a.s3.PresignPut(d.StorageKey, 15*time.Minute)
	if err != nil {
		serverErr(w, err)
		return
	}
	a.hub.Publish(c.Sub, "downloads")
	writeJSON(w, http.StatusCreated, map[string]any{"download": d, "upload_url": uploadURL})
}

func (a *App) handlePatchDownload(w http.ResponseWriter, r *http.Request, c *Claims) {
	id := r.PathValue("id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Status   *string `json:"status"`
		Progress *int    `json:"progress"`
		Error    *string `json:"error"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	d, err := a.store.GetDownload(ctx, c.Sub, id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	if d.Status != "uploading" {
		writeErr(w, http.StatusConflict, "download is already "+d.Status)
		return
	}

	switch {
	case req.Status != nil && *req.Status == "ready":
		size, exists, err := a.s3.Head(ctx, d.StorageKey)
		if err != nil {
			log.Printf("s3 head failed: %v", err)
			writeErr(w, http.StatusBadGateway, "storage unavailable")
			return
		}
		if !exists {
			writeErr(w, http.StatusConflict, "the file has not been uploaded")
			return
		}
		if size > a.cfg.MaxUploadBytes {
			_ = a.s3.Delete(ctx, d.StorageKey)
			_ = a.store.FailDownload(ctx, c.Sub, id, "file too large")
			a.hub.Publish(c.Sub, "downloads")
			writeErr(w, http.StatusRequestEntityTooLarge, "file too large")
			return
		}
		err = a.store.FinishDownload(ctx, c.Sub, id, size)
		if err != nil {
			serverErr(w, err)
			return
		}
	case req.Status != nil && *req.Status == "failed":
		msg := "upload failed"
		if req.Error != nil {
			msg = truncRunes(clean(*req.Error), 300)
		}
		if err := a.store.FailDownload(ctx, c.Sub, id, msg); err != nil {
			serverErr(w, err)
			return
		}
	case req.Status != nil:
		writeErr(w, http.StatusBadRequest, `status must be "ready" or "failed"`)
		return
	case req.Progress != nil:
		p := min(max(*req.Progress, 0), 100)
		if err := a.store.SetDownloadProgress(ctx, c.Sub, id, p); err != nil {
			serverErr(w, err)
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "nothing to update")
		return
	}

	d, err = a.store.GetDownload(ctx, c.Sub, id)
	if err != nil {
		serverErr(w, err)
		return
	}
	a.hub.Publish(c.Sub, "downloads")
	writeJSON(w, http.StatusOK, d)
}

func (a *App) handleDownloadURL(w http.ResponseWriter, r *http.Request, c *Claims) {
	id := r.PathValue("id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	d, err := a.store.GetDownload(r.Context(), c.Sub, id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	if d.Status != "ready" {
		writeErr(w, http.StatusConflict, "file is not ready ("+d.Status+")")
		return
	}
	const ttl = 10 * time.Minute
	u, err := a.s3.PresignGet(d.StorageKey, d.Name, ttl)
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": u, "expires_in": int(ttl.Seconds())})
}

func (a *App) handleDeleteDownload(w http.ResponseWriter, r *http.Request, c *Claims) {
	id := r.PathValue("id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	d, err := a.store.GetDownload(r.Context(), c.Sub, id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	// Delete the object first: if storage is down we keep the row so nothing is orphaned.
	if err := a.s3.Delete(r.Context(), d.StorageKey); err != nil {
		log.Printf("s3 delete failed: %v", err)
		writeErr(w, http.StatusBadGateway, "storage unavailable")
		return
	}
	if err := a.store.DeleteDownloadRow(r.Context(), c.Sub, id); err != nil {
		serverErr(w, err)
		return
	}
	a.hub.Publish(c.Sub, "downloads")
	w.WriteHeader(http.StatusNoContent)
}

// ---------- live events (SSE) ----------

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request, c *Claims) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // stop nginx from buffering the stream
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	flusher.Flush()

	ch, cancel := a.hub.Subscribe(c.Sub)
	defer cancel()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case topic := <-ch:
			fmt.Fprintf(w, "event: %s\ndata: {}\n\n", topic)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// ---------- background cleanup ----------

func (a *App) cleanupLoop(ctx context.Context) {
	a.cleanupOnce(ctx)
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.cleanupOnce(ctx)
		}
	}
}

func (a *App) cleanupOnce(ctx context.Context) {
	if users, err := a.store.FailStaleUploads(ctx); err != nil {
		log.Printf("cleanup: stale uploads: %v", err)
	} else {
		for _, u := range users {
			a.hub.Publish(u, "downloads")
		}
	}
	for {
		list, err := a.store.ExpiredDownloads(ctx, 100)
		if err != nil {
			log.Printf("cleanup: listing expired: %v", err)
			break
		}
		progressed := false
		for _, d := range list {
			if err := a.s3.Delete(ctx, d.StorageKey); err != nil {
				log.Printf("cleanup: deleting object %s: %v", d.StorageKey, err)
				continue
			}
			if err := a.store.DeleteDownloadRow(ctx, d.UserID, d.ID); err != nil {
				log.Printf("cleanup: deleting row %s: %v", d.ID, err)
				continue
			}
			progressed = true
			a.hub.Publish(d.UserID, "downloads")
		}
		if !progressed || len(list) < 100 {
			break
		}
	}
	if err := a.store.DeleteExpiredRefresh(ctx); err != nil {
		log.Printf("cleanup: refresh tokens: %v", err)
	}
}