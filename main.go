package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed version.json
var versionJSON []byte

type App struct {
	db            *sql.DB
	tmpl          *template.Template
	adminUser     string
	adminPass     string
	sessions      *SessionStore
	publicAddr    string
	publicPort    string
	publicBaseURL string
	browseRoot    string
	version       string
}

type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]time.Time
	ttl      time.Duration
}

func NewSessionStore(ttl time.Duration) *SessionStore {
	return &SessionStore{sessions: map[string]time.Time{}, ttl: ttl}
}

func (s *SessionStore) Create() string {
	id := randomToken(32)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = time.Now().Add(s.ttl)
	return id
}

func (s *SessionStore) Valid(id string) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sessions[id]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.sessions, id)
		return false
	}
	s.sessions[id] = time.Now().Add(s.ttl)
	return true
}

func (s *SessionStore) Destroy(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
}

type Link struct {
	ID            int64
	Token         string
	FilePath      string
	FileName      string
	Enabled       bool
	CreatedAt     time.Time
	DownloadCount int64
	Exists        bool
	Size          int64
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	adminAddr := envOr("ADMIN_ADDR", ":8080")
	publicAddr := envOr("PUBLIC_ADDR", ":8081")
	publicPort := os.Getenv("PUBLIC_PORT")
	publicBaseURL := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/")
	dbPath := envOr("DB_PATH", "./file_share.db")
	browseRoot, err := filepath.Abs(envOr("BROWSE_ROOT", "."))
	if err != nil {
		log.Fatalf("resolve BROWSE_ROOT: %v", err)
	}
	adminUser := os.Getenv("ADMIN_USER")
	adminPass := os.Getenv("ADMIN_PASSWORD")
	if adminUser == "" || adminPass == "" {
		log.Fatal("ADMIN_USER and ADMIN_PASSWORD must be set")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := initSchema(db); err != nil {
		log.Fatalf("init schema: %v", err)
	}

	tmpl, err := template.New("").Funcs(template.FuncMap{
		"fmtTime": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
		"fmtSize": humanSize,
	}).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		log.Fatalf("parse templates: %v", err)
	}

	var versionInfo struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionJSON, &versionInfo); err != nil {
		log.Fatalf("parse version.json: %v", err)
	}

	app := &App{
		db:            db,
		tmpl:          tmpl,
		adminUser:     adminUser,
		adminPass:     adminPass,
		sessions:      NewSessionStore(8 * time.Hour),
		publicAddr:    publicAddr,
		publicPort:    publicPort,
		publicBaseURL: publicBaseURL,
		browseRoot:    browseRoot,
		version:       versionInfo.Version,
	}

	adminMux := http.NewServeMux()
	adminMux.HandleFunc("GET /login", app.handleLoginGet)
	adminMux.HandleFunc("POST /login", app.handleLoginPost)
	adminMux.HandleFunc("POST /logout", app.handleLogout)
	adminMux.HandleFunc("GET /{$}", app.requireAuth(app.handleAdmin))
	adminMux.HandleFunc("GET /browse", app.requireAuth(app.handleBrowse))
	adminMux.HandleFunc("POST /links/new", app.requireAuth(app.handleLinkNew))
	adminMux.HandleFunc("POST /links/{id}/toggle", app.requireAuth(app.handleLinkToggle))
	adminMux.HandleFunc("POST /links/{id}/delete", app.requireAuth(app.handleLinkDelete))

	publicMux := http.NewServeMux()
	publicMux.HandleFunc("GET /d/{token}", app.handleDownload)

	go func() {
		log.Printf("admin server listening on %s (db=%s)", adminAddr, dbPath)
		if err := http.ListenAndServe(adminAddr, adminMux); err != nil {
			log.Fatalf("admin server: %v", err)
		}
	}()

	log.Printf("public download server listening on %s", publicAddr)
	if err := http.ListenAndServe(publicAddr, publicMux); err != nil {
		log.Fatalf("public server: %v", err)
	}
}

func initSchema(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS links (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			token           TEXT NOT NULL UNIQUE,
			file_path       TEXT NOT NULL,
			enabled         INTEGER NOT NULL DEFAULT 1,
			created_at      TEXT NOT NULL,
			download_count  INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_links_token ON links(token);
	`)
	return err
}

const sessionCookie = "fs_session"

func (a *App) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || !a.sessions.Valid(c.Value) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func constantTimeEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (a *App) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && a.sessions.Valid(c.Value) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a.render(w, "login.html", map[string]any{
		"Error":   r.URL.Query().Get("err"),
		"Version": a.version,
	})
}

func (a *App) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	user := r.FormValue("user")
	pass := r.FormValue("password")
	if !constantTimeEqual(user, a.adminUser) || !constantTimeEqual(pass, a.adminPass) {
		http.Redirect(w, r, "/login?err=Invalid+credentials", http.StatusSeeOther)
		return
	}
	id := a.sessions.Create()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.sessions.Destroy(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:   sessionCookie,
		Value:  "",
		Path:   "/",
		MaxAge: -1,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (a *App) handleAdmin(w http.ResponseWriter, r *http.Request) {
	links, err := a.listLinks()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.render(w, "admin.html", map[string]any{
		"Links":   links,
		"BaseURL": a.publicBaseURLFor(r),
		"Flash":   r.URL.Query().Get("flash"),
		"Error":   r.URL.Query().Get("err"),
		"Version": a.version,
	})
}

type browseEntry struct {
	Name    string
	Rel     string
	AbsPath string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

type browseCrumb struct {
	Name string
	Rel  string
}

func (a *App) handleBrowse(w http.ResponseWriter, r *http.Request) {
	rel := cleanBrowseRel(r.URL.Query().Get("dir"))
	target := a.browseRoot
	if rel != "" {
		target = filepath.Join(a.browseRoot, rel)
	}
	if !withinRoot(a.browseRoot, target) {
		http.Redirect(w, r, "/browse", http.StatusSeeOther)
		return
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		http.Redirect(w, r, "/?err="+urlEscape("Browse target not accessible"), http.StatusSeeOther)
		return
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape("Read directory: "+err.Error()), http.StatusSeeOther)
		return
	}
	var dirs, files []browseEntry
	for _, e := range entries {
		name := e.Name()
		be := browseEntry{
			Name:    name,
			Rel:     filepath.Join(rel, name),
			AbsPath: filepath.Join(target, name),
			IsDir:   e.IsDir(),
		}
		if fi, err := e.Info(); err == nil {
			be.Size = fi.Size()
			be.ModTime = fi.ModTime()
		}
		if be.IsDir {
			dirs = append(dirs, be)
		} else {
			files = append(files, be)
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name) })

	var crumbs []browseCrumb
	if rel != "" {
		parts := strings.Split(rel, string(os.PathSeparator))
		acc := ""
		for _, p := range parts {
			if acc == "" {
				acc = p
			} else {
				acc = filepath.Join(acc, p)
			}
			crumbs = append(crumbs, browseCrumb{Name: p, Rel: acc})
		}
	}
	parentRel := ""
	if rel != "" {
		parentRel = filepath.Dir(rel)
		if parentRel == "." {
			parentRel = ""
		}
	}

	a.render(w, "browse.html", map[string]any{
		"Root":      a.browseRoot,
		"Rel":       rel,
		"Crumbs":    crumbs,
		"Dirs":      dirs,
		"Files":     files,
		"HasParent": rel != "",
		"ParentRel": parentRel,
		"Version":   a.version,
	})
}

// cleanBrowseRel turns a user-supplied "dir" query value into a safe,
// root-relative path. It strips leading slashes and any ".." segments by
// resolving via filepath.Clean on a "/"-anchored copy.
func cleanBrowseRel(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := filepath.Clean("/" + raw)
	rel := strings.TrimPrefix(cleaned, string(os.PathSeparator))
	if rel == "." {
		return ""
	}
	return rel
}

func withinRoot(root, target string) bool {
	if target == root {
		return true
	}
	return strings.HasPrefix(target, root+string(os.PathSeparator))
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (a *App) publicBaseURLFor(r *http.Request) string {
	if a.publicBaseURL != "" {
		return a.publicBaseURL
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || host == "" {
		host = r.Host
	}
	// Prefer the externally-visible port (PUBLIC_PORT) over the internal
	// listen port — under Docker these differ when the container's :8081 is
	// published on a different host port.
	port := a.publicPort
	if port == "" {
		var err error
		_, port, err = net.SplitHostPort(a.publicAddr)
		if err != nil || port == "" {
			port = "8081"
		}
	}
	return "http://" + net.JoinHostPort(host, port)
}

func (a *App) listLinks() ([]Link, error) {
	rows, err := a.db.Query(`SELECT id, token, file_path, enabled, created_at, download_count FROM links ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var l Link
		var enabled int
		var createdAt string
		if err := rows.Scan(&l.ID, &l.Token, &l.FilePath, &enabled, &createdAt, &l.DownloadCount); err != nil {
			return nil, err
		}
		l.Enabled = enabled == 1
		l.FileName = filepath.Base(l.FilePath)
		l.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		if info, statErr := os.Stat(l.FilePath); statErr == nil {
			l.Exists = true
			l.Size = info.Size()
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (a *App) handleLinkNew(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	path := strings.TrimSpace(r.FormValue("file_path"))
	if path == "" {
		http.Redirect(w, r, "/?err=Path+required", http.StatusSeeOther)
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape("Invalid path: "+err.Error()), http.StatusSeeOther)
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape("File not accessible: "+err.Error()), http.StatusSeeOther)
		return
	}
	if info.IsDir() {
		http.Redirect(w, r, "/?err="+urlEscape("Path is a directory, not a file"), http.StatusSeeOther)
		return
	}
	token := randomToken(24)
	_, err = a.db.Exec(
		`INSERT INTO links (token, file_path, enabled, created_at) VALUES (?, ?, 1, ?)`,
		token, abs, time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape("DB error: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?flash="+urlEscape("Link created"), http.StatusSeeOther)
}

func (a *App) handleLinkToggle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	_, err = a.db.Exec(`UPDATE links SET enabled = 1 - enabled WHERE id = ?`, id)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?flash="+urlEscape("Link updated"), http.StatusSeeOther)
}

func (a *App) handleLinkDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	_, err = a.db.Exec(`DELETE FROM links WHERE id = ?`, id)
	if err != nil {
		http.Redirect(w, r, "/?err="+urlEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?flash="+urlEscape("Link deleted"), http.StatusSeeOther)
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	var filePath string
	var enabled int
	err := a.db.QueryRow(`SELECT file_path, enabled FROM links WHERE token = ?`, token).Scan(&filePath, &enabled)
	if errors.Is(err, sql.ErrNoRows) || enabled == 0 {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filePath)
	if err != nil {
		http.Error(w, "cannot open file", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	if _, err := a.db.Exec(`UPDATE links SET download_count = download_count + 1 WHERE token = ?`, token); err != nil {
		log.Printf("download counter update failed: %v", err)
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filepath.Base(filePath)))
	http.ServeContent(w, r, filepath.Base(filePath), info.ModTime(), f)
}

func (a *App) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
	}
}

func urlEscape(s string) string {
	return url.QueryEscape(s)
}
