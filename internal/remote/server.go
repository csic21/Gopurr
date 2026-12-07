package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopurr/internal/brand"
	"gopurr/internal/buildinfo"
	"gopurr/internal/localize"
)

//go:embed webui
var assetFiles embed.FS

// Server owns the HTTP listener and browser sessions. It has no reference to
// the kernel manager or the app's UI state; Host is the only bridge.
type Server struct {
	cfg  Config
	host Host
	auth *authState

	mu   sync.Mutex
	ln   net.Listener
	http *http.Server

	// ErrorHandler receives an unexpected Serve error after Start returned.
	ErrorHandler func(error)
}

func New(cfg Config, host Host) *Server {
	return &Server{cfg: cfg.Normalize(), host: host, auth: newAuthState()}
}

func (s *Server) Config() Config { return s.cfg }

func (s *Server) Start() error {
	if len(s.cfg.Token) < 16 {
		return errors.New("remote token must be at least 16 characters")
	}
	if err := s.cfg.Validate(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", s.cfg.Address())
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

// Serve is used by tests and by Start after binding. It never blocks.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		ln.Close()
		return errors.New("remote server already started")
	}
	s.ln = ln
	s.mu.Unlock()

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      3 * time.Minute,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	s.mu.Lock()
	s.http = srv
	s.mu.Unlock()
	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			if s.ErrorHandler != nil {
				s.ErrorHandler(err)
			} else {
				log.Printf("remote web: %v", err)
			}
		}
	}()
	return nil
}

func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	return s.cfg.Address()
}

func (s *Server) Stop(ctx context.Context) error {
	s.auth.clear()
	s.mu.Lock()
	srv := s.http
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/i18n", s.handleI18n)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("GET /api/session", s.withSession(s.handleSession))
	mux.HandleFunc("POST /api/logout", s.withMutation(s.handleLogout))
	mux.HandleFunc("GET /api/status", s.withSession(s.handleStatus))
	mux.HandleFunc("GET /api/groups", s.withSession(s.handleGroups))
	mux.HandleFunc("POST /api/select", s.withMutation(s.handleSelect))
	mux.HandleFunc("POST /api/mode", s.withMutation(s.handleMode))
	mux.HandleFunc("POST /api/system-proxy", s.withMutation(s.handleSystemProxy))
	mux.HandleFunc("POST /api/tun", s.withMutation(s.handleTun))
	mux.HandleFunc("GET /api/connections", s.withSession(s.handleConnections))
	mux.HandleFunc("DELETE /api/connections/{id}", s.withMutation(s.handleCloseConnection))
	mux.HandleFunc("DELETE /api/connections", s.withMutation(s.handleCloseAll))
	mux.HandleFunc("GET /api/logs", s.withSession(s.handleLogs))
	mux.HandleFunc("DELETE /api/logs", s.withMutation(s.handleClearLogs))
	mux.HandleFunc("POST /api/delay", s.withMutation(s.handleDelay))
	mux.HandleFunc("GET /favicon.ico", s.handleFavicon)
	mux.HandleFunc("GET /assets/", s.handleAsset)
	mux.HandleFunc("GET /", s.handleIndex)
	return s.securityHeaders(mux)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

type sessionContextKey struct{}

func (s *Server) withSession(next func(http.ResponseWriter, *http.Request, session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		sess, ok := s.auth.get(cookie.Value)
		if !ok {
			clearSessionCookie(w, r, s.cfg.TrustProxy)
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, sess)), sess)
	}
}

func (s *Server) withMutation(next func(http.ResponseWriter, *http.Request, session)) http.HandlerFunc {
	return s.withSession(func(w http.ResponseWriter, r *http.Request, sess session) {
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-origin request rejected")
			return
		}
		if !csrfMatches(sess.csrf, r.Header.Get("X-CSRF-Token")) {
			writeError(w, http.StatusForbidden, "invalid csrf token")
			return
		}
		next(w, r, sess)
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "cross-origin request rejected")
		return
	}
	ip := clientIP(r, s.cfg.TrustProxy)
	if ok, wait := s.auth.loginAllowed(ip); !ok {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds()+0.5)))
		writeError(w, http.StatusTooManyRequests, "too many attempts")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !tokenMatches(s.cfg.Token, strings.TrimSpace(req.Token)) {
		delay := s.auth.loginFailed(ip)
		s.audit(r, "login failed")
		if delay > 0 {
			w.Header().Set("Retry-After", fmt.Sprint(int(delay.Seconds()+0.5)))
			writeError(w, http.StatusTooManyRequests, "too many attempts")
			return
		}
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	s.auth.loginSucceeded(ip)
	token, csrf, err := s.auth.create(ip)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isSecureRequest(r, s.cfg.TrustProxy),
		MaxAge:   int(sessionTTL / time.Second),
	})
	s.audit(r, "login")
	writeJSON(w, r, http.StatusOK, s.sessionResponse(csrf))
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request, sess session) {
	writeJSON(w, r, http.StatusOK, s.sessionResponse(sess.csrf))
}

func (s *Server) sessionResponse(csrf string) map[string]any {
	return map[string]any{
		"authenticated": true,
		"csrf":          csrf,
		"lang":          s.host.Language(),
		"version":       buildinfo.Version,
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, _ session) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.auth.delete(cookie.Value)
	}
	clearSessionCookie(w, r, s.cfg.TrustProxy)
	s.audit(r, "logout")
	w.WriteHeader(http.StatusNoContent)
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request, trustProxy bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isSecureRequest(r, trustProxy),
		MaxAge:   -1,
	})
}

type cachedPayload struct {
	data         []byte
	contentType  string
	etag         string
	compressible bool
}

const gzipMinJSONBytes = 512

var (
	gzipWriterPool = sync.Pool{
		New: func() any {
			zw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return zw
		},
	}
	jsonBufPool = sync.Pool{
		New: func() any {
			return new(bytes.Buffer)
		},
	}

	staticAssetsOnce sync.Once
	staticAssetsMap  map[string]cachedPayload
	indexAssetData   []byte
	indexAssetErr    error

	i18nCacheOnce sync.Once
	i18nZHPayload cachedPayload
	i18nENPayload cachedPayload
)

func initStaticAssets() {
	staticAssetsOnce.Do(func() {
		indexAssetData, indexAssetErr = assetFiles.ReadFile("webui/index.html")
		assets := make(map[string]cachedPayload)
		_ = fs.WalkDir(assetFiles, "webui/assets", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			b, readErr := fs.ReadFile(assetFiles, p)
			if readErr != nil {
				return nil
			}
			rel := strings.TrimPrefix(p, "webui/assets/")
			assets[rel] = cachedPayload{
				data:         b,
				contentType:  resolveAssetContentType(rel),
				etag:         weakETag(b),
				compressible: isCompressibleAsset(rel),
			}
			return nil
		})
		assets["logo.svg"] = cachedPayload{
			data:         brand.LogoSVG,
			contentType:  resolveAssetContentType("logo.svg"),
			etag:         weakETag(brand.LogoSVG),
			compressible: true,
		}
		staticAssetsMap = assets
	})
}

func resolveAssetContentType(name string) string {
	ext := path.Ext(name)
	contentType := mime.TypeByExtension(ext)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if (strings.HasPrefix(contentType, "text/") || contentType == "image/svg+xml" || contentType == "application/javascript") && !strings.Contains(contentType, "charset=") {
		contentType += "; charset=utf-8"
	}
	return contentType
}

func isCompressibleAsset(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".css", ".svg", ".html":
		return true
	}
	return false
}

func getI18nPayload(lang string) cachedPayload {
	i18nCacheOnce.Do(func() {
		build := func(targetLang string) cachedPayload {
			out := make(map[string]string, len(webKeys))
			for _, key := range webKeys {
				out[key] = localize.Translate(targetLang, key)
			}
			var buf bytes.Buffer
			_ = json.NewEncoder(&buf).Encode(out)
			data := buf.Bytes()
			return cachedPayload{
				data:         data,
				contentType:  "application/json; charset=utf-8",
				etag:         weakETag(data),
				compressible: len(data) >= gzipMinJSONBytes,
			}
		}
		i18nZHPayload = build("zh-Hans")
		i18nENPayload = build("en")
	})
	if lang == "zh-Hans" {
		return i18nZHPayload
	}
	return i18nENPayload
}

func (s *Server) handleI18n(w http.ResponseWriter, r *http.Request) {
	entry := getI18nPayload(s.host.Language())
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("ETag", entry.etag)
	h.Set("Vary", "Accept-Encoding")
	if etagMatches(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", entry.contentType)
	writePayload(w, r, http.StatusOK, entry.data, entry.compressible)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	initStaticAssets()
	if indexAssetErr != nil {
		http.Error(w, "console unavailable", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", "Accept-Encoding")
	writePayload(w, r, http.StatusOK, indexAssetData, true)
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/assets/logo.svg", http.StatusTemporaryRedirect)
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/assets/")
	clean := path.Clean("/" + name)
	if clean == "/" || strings.Contains(clean, "..") {
		http.NotFound(w, r)
		return
	}
	clean = strings.TrimPrefix(clean, "/")
	initStaticAssets()
	asset, ok := staticAssetsMap[clean]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", asset.etag)
	if asset.compressible {
		h.Set("Vary", "Accept-Encoding")
	}
	if etagMatches(r.Header.Get("If-None-Match"), asset.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", asset.contentType)
	writePayload(w, r, http.StatusOK, asset.data, asset.compressible)
}

func (s *Server) audit(r *http.Request, action string) {
	log.Printf("remote web: %s from %s", action, clientIP(r, s.cfg.TrustProxy))
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) error {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return errors.New("content type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	writeJSONResponse(w, r, status, v, false)
}

func writeJSONWithETag(w http.ResponseWriter, r *http.Request, status int, v any) {
	writeJSONResponse(w, r, status, v, true)
}

func writeJSONResponse(w http.ResponseWriter, r *http.Request, status int, v any, withETag bool) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		buf.Reset()
		if buf.Cap() <= 1<<20 {
			jsonBufPool.Put(buf)
		}
	}()

	if err := json.NewEncoder(buf).Encode(v); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal error"}` + "\n"))
		return
	}

	data := buf.Bytes()
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if withETag {
		etag := weakETag(data)
		h.Set("ETag", etag)
		h.Set("Vary", "Accept-Encoding")
		if r != nil && etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	} else if len(data) >= gzipMinJSONBytes {
		h.Set("Vary", "Accept-Encoding")
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	writePayload(w, r, status, data, len(data) >= gzipMinJSONBytes)
}

func writePayload(w http.ResponseWriter, r *http.Request, status int, data []byte, compress bool) {
	if r != nil && r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}
	if compress && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(status)
		zw := gzipWriterPool.Get().(*gzip.Writer)
		zw.Reset(w)
		_, _ = zw.Write(data)
		_ = zw.Close()
		zw.Reset(io.Discard)
		gzipWriterPool.Put(zw)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func weakETag(data []byte) string {
	sum := sha256.Sum256(data)
	var buf [3 + 32 + 1]byte
	buf[0] = 'W'
	buf[1] = '/'
	buf[2] = '"'
	hex.Encode(buf[3:35], sum[:16])
	buf[35] = '"'
	return string(buf[:])
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	rest := ifNoneMatch
	for rest != "" {
		var token string
		if idx := strings.IndexByte(rest, ','); idx >= 0 {
			token = rest[:idx]
			rest = rest[idx+1:]
		} else {
			token = rest
			rest = ""
		}
		token = strings.TrimSpace(token)
		if token == "*" {
			return true
		}
		if strings.TrimPrefix(token, "W/") == want {
			return true
		}
	}
	return false
}

func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, header := range r.Header.Values("Accept-Encoding") {
		rest := header
		for rest != "" {
			var item string
			if idx := strings.IndexByte(rest, ','); idx >= 0 {
				item = rest[:idx]
				rest = rest[idx+1:]
			} else {
				item = rest
				rest = ""
			}
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			name, params, hasParams := strings.Cut(item, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			if !hasParams {
				return true
			}
			q := 1.0
			paramRest := params
			for paramRest != "" {
				var param string
				if pIdx := strings.IndexByte(paramRest, ';'); pIdx >= 0 {
					param = paramRest[:pIdx]
					paramRest = paramRest[pIdx+1:]
				} else {
					param = paramRest
					paramRest = ""
				}
				k, v, ok := strings.Cut(param, "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
						q = parsed
					}
				}
			}
			if q > 0 {
				return true
			}
		}
	}
	return false
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSONResponse(w, nil, status, map[string]string{"error": message}, false)
}
