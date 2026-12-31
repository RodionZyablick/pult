package main

import (
	"context"
	"encoding/json"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type level struct {
	scale, q int
	fps      int
}

// От лучшего качества к самой слабой сети.
var levels = []level{{1, 78, 18}, {1, 60, 12}, {1, 42, 8}, {2, 50, 6}, {2, 30, 3}}

type inMsg struct {
	T    string  `json:"t"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	DX   float64 `json:"dx"`
	DY   float64 `json:"dy"`
	B    int     `json:"b"`
	D    bool    `json:"d"`
	N    uint32  `json:"n"`
	S    string  `json:"s"`
	ID   string  `json:"id"`
	Mode string  `json:"mode"`
}

type session struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	in     Input

	mu       sync.Mutex
	inflight map[uint32]sent
	lvl      int
	good     int
	mode     string // auto, sharp, save
	display  int
	paused   bool
	refresh  bool
	cur      Display

	wake chan struct{}
	keys map[uint16]bool
	btns map[int]bool
}

type sent struct {
	at   time.Time
	size int
}

func (s *session) sendJSON(v any) {
	b, _ := json.Marshal(v)
	s.write(websocket.MessageText, b)
}

func (s *session) write(t websocket.MessageType, b []byte) {
	ctx, c := context.WithTimeout(s.ctx, 25*time.Second)
	defer c()
	if s.conn.Write(ctx, t, b) != nil {
		s.cancel()
	}
}

func (s *session) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ack подстраивает качество под реальное время доставки кадра.
func (s *session) ack(n uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.inflight[n]
	if !ok {
		return
	}
	delete(s.inflight, n)
	rtt := time.Since(f.at)
	switch {
	case rtt > 900*time.Millisecond:
		s.good = 0
		if s.lvl < len(levels)-1 {
			s.lvl++
		}
	case rtt < 350*time.Millisecond && f.size > 12000:
		if s.good++; s.good >= 6 && s.lvl > 0 {
			s.lvl--
			s.good = 0
		}
	}
}

func (s *session) currentLevel() int {
	switch s.mode {
	case "sharp":
		return 0
	case "save":
		return max(s.lvl, 3)
	}
	return s.lvl
}

// stream снимает и отправляет экран, пока жив клиент.
func (s *session) stream(newCap func() Capturer) {
	runtime.LockOSThread() // поток не освобождаем: он привязан к рабочему столу
	defer s.cancel()
	c := newCap()
	defer c.Close()
	var (
		t          tiler
		seq        uint32
		lastDirty  = time.Now()
		lastCur    [2]int
		lastLvl    = -1
		failed     bool
		nDisplays  = -1
		lastSentQ  int
		retryDelay = 300 * time.Millisecond
	)
	sleep := func(d time.Duration) bool {
		select {
		case <-s.ctx.Done():
			return false
		case <-s.wake:
			return true
		case <-time.After(d):
			return true
		}
	}
	for s.ctx.Err() == nil {
		start := time.Now()
		s.mu.Lock()
		busy, paused := len(s.inflight) >= 2, s.paused
		li, disp := s.currentLevel(), s.display
		if s.refresh {
			t.reset()
			s.refresh = false
		}
		s.mu.Unlock()
		if busy || paused {
			sleep(time.Second)
			continue
		}
		ds := c.Displays()
		if len(ds) == 0 {
			sleep(retryDelay)
			continue
		}
		disp %= len(ds)
		if len(ds) != nDisplays {
			nDisplays = len(ds)
			s.sendJSON(map[string]any{"t": "displays", "n": nDisplays, "i": disp})
		}
		d := ds[disp]
		s.mu.Lock()
		s.cur = d
		s.mu.Unlock()
		img, err := c.Capture(d)
		if err != nil {
			if !failed {
				log.Print("захват экрана: ", err)
				s.sendJSON(map[string]any{"t": "noscreen"})
				failed = true
			}
			sleep(retryDelay)
			continue
		}
		failed = false
		if x, y, ok := c.Cursor(); ok && lastCur != [2]int{x, y} {
			lastCur = [2]int{x, y}
			s.sendJSON(map[string]any{"t": "cur", "x": float64(x-d.X) / float64(d.W), "y": float64(y-d.Y) / float64(d.H)})
		}
		lv := levels[li]
		if li != lastLvl {
			lastLvl = li
			s.sendJSON(map[string]any{"t": "level", "n": li})
		}
		base := 1
		for d.W/base > 2600 { // 4K на телефоне не нужен
			base++
		}
		img = shrink(img, base*lv.scale)
		dirty := t.diff(img)
		rs := t.rects(dirty)
		lastSentQ = lv.q
		if len(rs) > 0 {
			lastDirty = start
			for i, v := range dirty {
				if v {
					t.lossy[i] = lv.q < 78
				}
			}
		} else if time.Since(lastDirty) > 600*time.Millisecond {
			// Картинка замерла: дошлём резкую версию небольшими порциями.
			m, n := make([]bool, len(t.lossy)), 0
			for i, v := range t.lossy {
				if v && n < 60 {
					m[i], t.lossy[i] = true, false
					n++
				}
			}
			rs = t.rects(m)
			lastSentQ = 78
		}
		if len(rs) > 0 {
			seq++
			b, err := encodeFrame(img, seq, rs, lastSentQ)
			if err != nil {
				log.Print("кодирование: ", err)
				return
			}
			s.mu.Lock()
			s.inflight[seq] = sent{time.Now(), len(b)}
			s.mu.Unlock()
			s.write(websocket.MessageBinary, b)
		}
		gap := time.Second / time.Duration(lv.fps)
		if time.Since(lastDirty) > 3*time.Second {
			gap = 200 * time.Millisecond
		}
		sleep(max(gap-time.Since(start), 5*time.Millisecond))
		// Ввод будит цикл раньше срока, но не чаще ~25 кадров в секунду.
		if d := 40*time.Millisecond - time.Since(start); d > 0 {
			time.Sleep(d)
		}
	}
}

func (s *session) release() {
	for k := range s.keys {
		s.in.Key(k, false)
	}
	for b := range s.btns {
		s.in.Button(b, false)
	}
}

func (s *session) read() {
	defer s.release() // чтобы после обрыва не залипли клавиши
	for {
		_, b, err := s.conn.Read(s.ctx)
		if err != nil {
			return
		}
		var m inMsg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		s.handle(m)
	}
}

func (s *session) handle(m inMsg) {
	s.mu.Lock()
	d := s.cur
	s.mu.Unlock()
	if m.T != "ack" && m.T != "ping" {
		defer s.poke()
	}
	switch m.T {
	case "ack":
		s.ack(m.N)
		s.poke()
	case "ping":
		s.sendJSON(map[string]any{"t": "pong", "n": m.N})
	case "move":
		if d.W > 0 {
			x, y := min(max(m.X, 0), 1), min(max(m.Y, 0), 1)
			s.in.Move(d.X+int(x*float64(d.W-1)+.5), d.Y+int(y*float64(d.H-1)+.5))
		}
	case "btn":
		if m.B >= 0 && m.B <= 2 {
			if m.D {
				s.btns[m.B] = true
			} else {
				delete(s.btns, m.B)
			}
			s.in.Button(m.B, m.D)
		}
	case "wheel":
		lim := func(v float64) int { return int(min(max(v, -2400), 2400)) }
		s.in.Wheel(lim(m.DX), lim(m.DY))
	case "key":
		if vk, ok := vks[m.S]; ok {
			if m.D {
				s.keys[vk] = true
			} else {
				delete(s.keys, vk)
			}
			s.in.Key(vk, m.D)
		}
	case "combo":
		if ks, err := parseCombo(m.S); err == nil {
			pressCombo(s.in, ks)
		}
	case "text":
		s.in.Text(m.S)
	case "paste":
		err := s.in.SetClipboard(m.S)
		if err == nil {
			time.Sleep(60 * time.Millisecond)
			pressCombo(s.in, []uint16{vks["ctrl"], vks["v"]})
			if m.D {
				time.Sleep(350 * time.Millisecond)
				pressCombo(s.in, []uint16{vks["enter"]})
			}
		} else {
			log.Print("буфер обмена: ", err)
		}
		s.sendJSON(map[string]any{"t": "pasted", "id": m.ID, "ok": err == nil})
	case "copy": // Ctrl+C, затем отдать текст; без S просто прочитать буфер
		if m.D {
			pressCombo(s.in, []uint16{vks["ctrl"], vks["c"]})
			time.Sleep(250 * time.Millisecond)
		}
		txt, err := s.in.GetClipboard()
		s.sendJSON(map[string]any{"t": "clip", "id": m.ID, "s": txt, "ok": err == nil})
	case "run":
		pressCombo(s.in, []uint16{vks["win"], vks["r"]})
		time.Sleep(600 * time.Millisecond)
		s.in.Text(m.S)
		time.Sleep(150 * time.Millisecond)
		pressCombo(s.in, []uint16{vks["enter"]})
	case "lock":
		s.in.Lock()
	case "cad":
		s.in.CtrlAltDel()
	case "mode":
		s.mu.Lock()
		s.mode = m.Mode
		s.mu.Unlock()
	case "display":
		s.mu.Lock()
		s.display = max(int(m.N%64), 0)
		s.refresh = true
		s.mu.Unlock()
	case "pause":
		s.mu.Lock()
		s.paused = m.D
		if !m.D {
			s.refresh = true
			clear(s.inflight)
		}
		s.mu.Unlock()
	}
}
