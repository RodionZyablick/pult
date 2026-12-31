package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiff(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 150))
	var tl tiler
	count := func(m []bool) (n int) {
		for _, v := range m {
			if v {
				n++
			}
		}
		return
	}
	d := tl.diff(img)
	if count(d) != 12 {
		t.Fatal("первый кадр должен быть полным", count(d))
	}
	area := 0
	for _, r := range tl.rects(d) {
		area += r.Dx() * r.Dy()
	}
	if area != 200*150 {
		t.Fatal("плитки не покрывают кадр", area)
	}
	if count(tl.diff(img)) != 0 {
		t.Fatal("лишние изменения")
	}
	img.Set(199, 149, color.White)
	d = tl.diff(img)
	rs := tl.rects(d)
	if len(rs) != 1 || rs[0] != image.Rect(192, 128, 200, 150) {
		t.Fatal(rs)
	}
	b, err := encodeFrame(img, 7, rs, 80)
	if err != nil || binary.BigEndian.Uint32(b[1:]) != 7 {
		t.Fatal(err)
	}
	n := binary.BigEndian.Uint32(b[19:])
	if j, err := jpeg.Decode(bytes.NewReader(b[23 : 23+n])); err != nil || j.Bounds().Dx() != 8 {
		t.Fatal(err)
	}
}

func testServer(t *testing.T) (*Server, http.Handler) {
	dir := t.TempDir()
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.FilesDir = filepath.Join(dir, "files")
	cfg.setPassword("correct horse")
	s := &Server{cfg: cfg, in: newInput(), newCap: newCapturer}
	return s, s.handler()
}

func do(h http.Handler, m, u, body, tok string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(m, u, strings.NewReader(body))
	if tok != "" {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAuth(t *testing.T) {
	s, h := testServer(t)
	for _, u := range []string{"/ws", "/api/files", "/api/files/a", "/api/buttons", "/api/me"} {
		if c := do(h, "GET", u, "", "").Code; c != 401 {
			t.Error(u, c)
		}
	}
	w := do(h, "POST", "/api/login", `{"password":"correct horse"}`, "")
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	ck := w.Result().Cookies()[0]
	if !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode {
		t.Error("слабая cookie")
	}
	if do(h, "GET", "/api/me", "", ck.Value).Code != 200 {
		t.Error("вход не сработал")
	}
	c2, _ := loadConfig(filepath.Dir(s.cfg.path))
	if !c2.validToken(ck.Value) {
		t.Error("вход не пережил перезапуск")
	}
	if c := do(h, "POST", "/api/files/x", "a", ck.Value, "Sec-Fetch-Site", "cross-site").Code; c != 403 {
		t.Error("чужой сайт прошёл", c)
	}
	do(h, "POST", "/api/logout", "", ck.Value)
	if do(h, "GET", "/api/me", "", ck.Value).Code != 401 {
		t.Error("выход не сработал")
	}
	for i := 0; i < 5; i++ {
		do(h, "POST", "/api/login", `{"password":"bad"}`, "")
	}
	if c := do(h, "POST", "/api/login", `{"password":"correct horse"}`, "").Code; c != 429 {
		t.Error("перебор не ограничен", c)
	}
}

func TestFiles(t *testing.T) {
	s, h := testServer(t)
	tok, _ := s.cfg.newToken()
	for i := 0; i < 2; i++ {
		if w := do(h, "POST", "/api/files/%D0%BE%D1%82%D1%87%D1%91%D1%82.txt", "привет", tok); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if w := do(h, "GET", "/api/files/%D0%BE%D1%82%D1%87%D1%91%D1%82%20(1).txt", "", tok); w.Body.String() != "привет" {
		t.Error("второй файл", w.Code)
	}
	os.WriteFile(filepath.Join(filepath.Dir(s.cfg.FilesDir), "secret"), []byte("s"), 0o600)
	os.Symlink("../secret", filepath.Join(s.cfg.FilesDir, "link"))
	for _, n := range []string{"..%2Fsecret", "..%5Csecret", "link", "a:b", "C:%5Cx"} {
		if c := do(h, "GET", "/api/files/"+n, "", tok).Code; c != 404 {
			t.Error("утечка", n, c)
		}
	}
	if c := do(h, "POST", "/api/files/..%2Fevil", "x", tok).Code; c != 400 {
		t.Error(c)
	}
}

func TestButtons(t *testing.T) {
	s, h := testServer(t)
	tok, _ := s.cfg.newToken()
	for body, want := range map[string]int{
		`[{"label":"a","keys":"ctrl+shift+t"}]`: 204, `[{"label":"a","run":"notepad"}]`: 204,
		`[{"label":"a","keys":"ctrl+нет"}]`: 400, `[{"label":"a"}]`: 400, `[{"label":"","run":"x"}]`: 400,
	} {
		if c := do(h, "PUT", "/api/buttons", body, tok).Code; c != want {
			t.Error(body, c)
		}
	}
}

func TestRate(t *testing.T) {
	r, now := newRate(), time.Now()
	step := func(n int, rtt time.Duration) {
		for i := 0; i < n; i++ {
			now = now.Add(16 * time.Millisecond)
			r.ack(rtt, r.bps/8/60, false, now)
		}
	}
	step(600, 40*time.Millisecond)
	if r.bps < 10_000_000 {
		t.Error("на хорошей сети скорость не растёт", r.bps)
	}
	step(200, 600*time.Millisecond)
	if r.bps > 1_500_000 || r.fps("auto") > 30 {
		t.Error("на забитой сети скорость не упала", r.bps)
	}
	step(3000, 50*time.Millisecond)
	if r.bps < 5_000_000 {
		t.Error("скорость не восстановилась", r.bps)
	}
	r.limits("save")
	if r.bps > 1_200_000 {
		t.Error("экономия не действует")
	}
	step(3000, 400*time.Millisecond) // просто далёкая сеть, без очереди
	if r.bps < 1_000_000 {
		t.Error("постоянная задержка принята за очередь", r.bps)
	}
}

func TestPeers(t *testing.T) {
	calls := 0
	p := peers{run: func(...string) ([]byte, error) {
		calls++
		return []byte(`{"Self":{"HostName":"B","DNSName":"b.x.ts.net.","OS":"windows"},"Peer":{"1":{"HostName":"A","DNSName":"a.x.ts.net.","OS":"windows","Online":true},"2":{"HostName":"tel","DNSName":"t.x.ts.net.","OS":"android","Online":true},"3":{"HostName":"evil","DNSName":"evil.com.","OS":"windows"}}}`), nil
	}, probe: func(u string) bool { return u == "https://a.x.ts.net/" }}
	l := p.list()
	p.list()
	if len(l) != 2 || !l[0].Self || l[1].Name != "A" || !l[1].Pult || calls != 1 {
		t.Fatal(l, calls)
	}
}

func TestQR(t *testing.T) {
	q := qrText("https://rabota.tail1234.ts.net/")
	ls := strings.Split(strings.TrimSpace(q), "\n")
	if len(ls) < 14 || len([]rune(ls[0])) != len([]rune(ls[5])) {
		t.Fatal(q)
	}
}
