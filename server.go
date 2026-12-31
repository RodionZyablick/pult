package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

//go:embed web
var webFS embed.FS

const (
	cookieName = "pult"
	version    = "2.0.0"
)

type Server struct {
	cfg    *Config
	in     Input
	newCap func() Capturer
	peers  peers

	mu     sync.Mutex
	active *session

	loginMu sync.Mutex
	fails   int
	until   time.Time
}

func (s *Server) handler() http.Handler {
	web, _ := fs.Sub(webFS, "web")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web))
	mux.HandleFunc("GET /pult.apk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		http.ServeFileFS(w, r, web, "pult.apk")
	})
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.auth(s.logout))
	mux.HandleFunc("GET /api/me", s.auth(func(w http.ResponseWriter, r *http.Request) {
		host, _ := os.Hostname()
		writeJSON(w, map[string]any{"host": host, "version": version})
	}))
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"app": "pult", "version": version})
	})
	mux.HandleFunc("GET /api/peers", s.auth(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.peers.list()) }))
	mux.HandleFunc("GET /api/buttons", s.auth(s.getButtons))
	mux.HandleFunc("PUT /api/buttons", s.auth(s.putButtons))
	mux.HandleFunc("GET /api/files", s.auth(s.listFiles))
	mux.HandleFunc("GET /api/files/{name}", s.auth(s.getFile))
	mux.HandleFunc("POST /api/files/{name}", s.auth(s.putFile))
	mux.HandleFunc("GET /ws", s.auth(s.ws))
	// Запросы с чужих сайтов отклоняются.
	csrf := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		csrf.Handler(mux).ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil || !s.cfg.validToken(c.Value) {
			http.Error(w, "нужен вход", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var q struct{ Password string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, "плохой запрос", http.StatusBadRequest)
		return
	}
	s.loginMu.Lock() // проверки идут по одной, перебор невозможно распараллелить
	defer s.loginMu.Unlock()
	if d := time.Until(s.until); d > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		http.Error(w, "слишком много попыток, подождите "+strconv.Itoa(int(d.Seconds())+1)+" с", http.StatusTooManyRequests)
		return
	}
	if !s.cfg.checkPassword(q.Password) {
		if s.fails++; s.fails >= 5 {
			s.until = time.Now().Add(min(time.Second<<min(s.fails-1, 10), 5*time.Minute))
		}
		log.Printf("неверный пароль, попытка %d", s.fails)
		http.Error(w, "неверный пароль", http.StatusForbidden)
		return
	}
	s.fails = 0
	t, err := s.cfg.newToken()
	if err != nil {
		log.Print("сохранение настроек: ", err)
		http.Error(w, "не удалось сохранить вход", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: t, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(tokenLife.Seconds())})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie(cookieName)
	s.cfg.dropToken(c.Value)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true})
	s.mu.Lock()
	if s.active != nil {
		s.active.cancel()
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getButtons(w http.ResponseWriter, r *http.Request) {
	s.cfg.mu.Lock()
	b := append([]Button{}, s.cfg.Buttons...)
	s.cfg.mu.Unlock()
	writeJSON(w, b)
}

func (s *Server) putButtons(w http.ResponseWriter, r *http.Request) {
	var bs []Button
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&bs) != nil || len(bs) > 100 {
		http.Error(w, "плохой запрос", http.StatusBadRequest)
		return
	}
	for _, b := range bs {
		if strings.TrimSpace(b.Label) == "" || (b.Keys == "") == (b.Run == "") {
			http.Error(w, "нужны название и действие", http.StatusBadRequest)
			return
		}
		if b.Keys != "" {
			if _, err := parseCombo(b.Keys); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	s.cfg.mu.Lock()
	s.cfg.Buttons = bs
	err := s.cfg.save()
	s.cfg.mu.Unlock()
	if err != nil {
		http.Error(w, "не удалось сохранить", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// os.Root не выпускает за пределы папки даже через ссылки.
func (s *Server) root() (*os.Root, error) {
	if err := os.MkdirAll(s.cfg.FilesDir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenRoot(s.cfg.FilesDir)
}

func goodName(n string) bool {
	return n != "" && n != "." && n != ".." && len(n) < 240 && !strings.ContainsAny(n, "/\\:*?\"<>|") &&
		!strings.ContainsFunc(n, func(r rune) bool { return r < 32 }) && !strings.HasSuffix(n, ".") && !strings.HasSuffix(n, " ")
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	type item struct {
		Name string    `json:"name"`
		Size int64     `json:"size"`
		Time time.Time `json:"time"`
	}
	out := []item{}
	root, err := s.root()
	if err == nil {
		defer root.Close()
		var es []fs.DirEntry
		if es, err = fs.ReadDir(root.FS(), "."); err == nil {
			for _, e := range es {
				if i, e2 := e.Info(); e2 == nil && i.Mode().IsRegular() && !strings.HasSuffix(e.Name(), ".part") {
					out = append(out, item{e.Name(), i.Size(), i.ModTime()})
				}
			}
		}
	}
	if err != nil {
		log.Print("файлы: ", err)
		http.Error(w, "папка недоступна", http.StatusInternalServerError)
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	writeJSON(w, map[string]any{"dir": s.cfg.FilesDir, "files": out})
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	root, err := s.root()
	if err != nil || !goodName(name) {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil || !i.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", i.ModTime(), f)
}

func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !goodName(name) {
		http.Error(w, "недопустимое имя файла", http.StatusBadRequest)
		return
	}
	root, err := s.root()
	if err != nil {
		http.Error(w, "папка недоступна", http.StatusInternalServerError)
		return
	}
	defer root.Close()
	// Имя занимаем сразу, существующие файлы не перезаписываем.
	ext := filepath.Ext(name)
	stem, final := strings.TrimSuffix(name, ext), name
	var hold *os.File
	for i := 1; ; i++ {
		hold, err = root.OpenFile(final, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if !errors.Is(err, os.ErrExist) || i > 999 {
			break
		}
		final = stem + " (" + strconv.Itoa(i) + ")" + ext
	}
	if err != nil {
		log.Print("файлы: ", err)
		http.Error(w, "не удалось создать файл", http.StatusInternalServerError)
		return
	}
	n, err := io.Copy(hold, r.Body)
	if e := hold.Close(); err == nil {
		err = e
	}
	if err != nil {
		root.Remove(final) // недокачанный файл не оставляем
		log.Print("файлы: ", err)
		http.Error(w, "загрузка прервалась", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"name": final, "size": n})
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	// websocket.Accept сам сверяет Origin с Host.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	conn.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	ss := &session{conn: conn, ctx: ctx, cancel: cancel, in: s.in, inflight: map[uint32]sent{}, lvl: 1, rate: newRate(),
		wake: make(chan struct{}, 1), keys: map[uint16]bool{}, btns: map[int]bool{}}
	s.mu.Lock()
	old := s.active
	s.active = ss
	s.mu.Unlock()
	if old != nil { // управление переходит на новое устройство
		go func() {
			old.conn.Close(4001, "taken")
			old.cancel()
		}()
	}
	log.Print("подключение открыто")
	go ss.stream(s.newCap)
	ss.read()
	cancel()
	conn.CloseNow()
	s.mu.Lock()
	if s.active == ss {
		s.active = nil
	}
	s.mu.Unlock()
	log.Print("подключение закрыто")
}
