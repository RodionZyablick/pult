package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Качество JPEG, когда видео недоступно: от лучшего к самой слабой сети.
type level struct{ scale, q, fps int }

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
	H264 bool    `json:"h264"`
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
	ready    bool // клиент сообщил, что умеет показывать
	refresh  bool
	video    bool // клиент умеет H.264
	compat   bool
	rate     *rate
	cur      Display

	wake chan struct{}
	keys map[uint16]bool
	btns map[int]bool
}

type sent struct {
	at    time.Time
	size  int
	key   bool
	video bool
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
	if f.video {
		s.rate.ack(rtt, f.size, f.key, time.Now())
		return
	}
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
		pic                       = pictures{s: s}
		vid                       = video{s: s}
		lastX, lastY, lastDisplay = -1, -1, -1
		lastShape, lastMethod     string
		failed                    bool
		nDisplays                 = -1
	)
	defer vid.close()
	sleep := func(d time.Duration) {
		if d <= 0 {
			return
		}
		select {
		case <-s.ctx.Done():
		case <-s.wake:
		case <-time.After(d):
		}
	}
	next := time.Now()
	for s.ctx.Err() == nil {
		s.mu.Lock()
		paused, disp, isVideo, compat := s.paused || !s.ready, s.display, s.video && haveH264 && !vid.broken, s.compat
		fps := levels[s.currentLevel()].fps
		full := 2
		if isVideo {
			fps = s.rate.fps(s.mode)
			full = s.rate.inflight(fps)
		}
		busy := len(s.inflight) >= full
		refresh := s.refresh
		s.refresh = false
		s.mu.Unlock()
		if refresh {
			pic.t.reset()
			vid.force = true
		}
		if paused {
			sleep(time.Second)
			continue
		}
		if busy { // ждём подтверждения, кадры не копим
			sleep(200 * time.Millisecond)
			continue
		}
		if d := time.Until(next); d > 0 { // ровный темп кадров
			time.Sleep(d)
		}
		next = time.Now().Add(time.Second / time.Duration(fps))

		c.SetCompat(compat)
		ds := c.Displays()
		if len(ds) == 0 {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		disp %= len(ds)
		if len(ds) != nDisplays || disp != lastDisplay {
			nDisplays, lastDisplay = len(ds), disp
			s.sendJSON(map[string]any{"t": "displays", "n": nDisplays, "i": disp})
		}
		d := ds[disp]
		s.mu.Lock()
		s.cur = d
		s.mu.Unlock()
		if x, y, shape, ok := c.Cursor(); ok && (x != lastX || y != lastY || shape != lastShape) {
			lastX, lastY, lastShape = x, y, shape
			s.sendJSON(map[string]any{"t": "cur", "x": float64(x-d.X) / float64(d.W), "y": float64(y-d.Y) / float64(d.H), "s": shape})
		}
		f, changed, err := c.Capture(d)
		if err != nil {
			if !failed {
				log.Print("захват экрана: ", err)
				s.sendJSON(map[string]any{"t": "noscreen"})
				failed = true
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}
		failed = false
		if m := c.Method(); m != lastMethod {
			lastMethod = m
			log.Print("способ захвата: ", m)
			s.sendJSON(map[string]any{"t": "method", "s": m})
		}
		if isVideo {
			vid.push(f, changed, fps)
		} else {
			pic.push(f)
		}
	}
}

// pictures отправляет изменившиеся участки картинками JPEG.
type pictures struct {
	s         *session
	t         tiler
	seq       uint32
	lastDirty time.Time
	lastLvl   int
}

func (p *pictures) push(f *Frame) {
	s := p.s
	s.mu.Lock()
	li := s.currentLevel()
	s.mu.Unlock()
	lv := levels[li]
	if li+1 != p.lastLvl {
		p.lastLvl = li + 1
		s.sendJSON(map[string]any{"t": "level", "n": li})
	}
	img := shrink(f.rgba(), scaleFor(f.W)*lv.scale)
	dirty := p.t.diff(img)
	rs, q := p.t.rects(dirty), lv.q
	if len(rs) > 0 {
		p.lastDirty = time.Now()
		for i, v := range dirty {
			if v {
				p.t.lossy[i] = lv.q < 78
			}
		}
	} else if time.Since(p.lastDirty) > 600*time.Millisecond {
		// Картинка замерла: дошлём резкую версию небольшими порциями.
		m, n := make([]bool, len(p.t.lossy)), 0
		for i, v := range p.t.lossy {
			if v && n < 60 {
				m[i], p.t.lossy[i] = true, false
				n++
			}
		}
		rs, q = p.t.rects(m), 78
	}
	if len(rs) == 0 {
		return
	}
	p.seq++
	b, err := encodeFrame(img, p.seq, rs, q)
	if err != nil {
		log.Print("кодирование: ", err)
		s.cancel()
		return
	}
	s.sendFrame(p.seq, b, false, false)
}

// scaleFor: экраны шире 2600 точек уменьшаются в целое число раз.
func scaleFor(w int) int {
	n := 1
	for w/n > 2600 {
		n++
	}
	return n
}

func (s *session) sendFrame(seq uint32, b []byte, key, video bool) {
	s.mu.Lock()
	s.inflight[seq] = sent{time.Now(), len(b), key, video}
	s.mu.Unlock()
	s.write(websocket.MessageBinary, b)
}

// video отправляет экран потоком H.264.
type video struct {
	s      *session
	enc    *videoEncoder
	scale  int
	prev   *Frame
	seq    uint32
	force  bool
	broken bool
	still  int // кадров подряд без изменений
	fps    int
	bps    int
	t0     time.Time
	info   time.Time
}

func (v *video) close() {
	if v.enc != nil {
		v.enc.close()
		v.enc = nil
	}
}

// После остановки картинки ещё немного кадров доводят её до полной чёткости.
const settleFrames = 25

func (v *video) push(f *Frame, changed bool, fps int) {
	s := v.s
	if v.prev == nil || v.prev.W != f.W || v.prev.H != f.H {
		v.prev = newFrame(f.W, f.H)
		v.close()
		changed = true
		copy(v.prev.Pix, f.Pix)
	} else if changed {
		changed = v.update(f)
	}
	if changed || v.force {
		v.still = 0
	} else if v.still++; v.still > settleFrames {
		return
	}
	s.mu.Lock()
	bps := s.rate.bps
	s.mu.Unlock()
	if v.enc == nil {
		v.scale = scaleFor(f.W)
		e, err := newVideoEncoder(f.W/v.scale&^1, f.H/v.scale&^1, fps, bps)
		if err != nil {
			log.Print(err, ", перехожу на картинки")
			v.broken = true
			return
		}
		v.enc, v.fps, v.bps, v.force, v.t0 = e, fps, bps, true, time.Now()
	} else if fps != v.fps || bps > v.bps*11/10 || bps < v.bps*9/10 {
		v.enc.rate(fps, bps)
		v.fps, v.bps = fps, bps
	}
	if time.Since(v.info) > 2*time.Second {
		v.info = time.Now()
		s.sendJSON(map[string]any{"t": "rate", "n": v.bps, "fps": v.fps})
	}
	v.seq++
	// u8 тип=2, u32 номер, u8 ключевой, u16 ширина, u16 высота, затем H.264 Annex B.
	head := binary.BigEndian.AppendUint32(make([]byte, 0, 64<<10), v.seq)
	head = append([]byte{2}, head...)
	head = append(head, 0)
	head = binary.BigEndian.AppendUint16(head, uint16(v.enc.w))
	head = binary.BigEndian.AppendUint16(head, uint16(v.enc.h))
	b, key, err := v.enc.encode(f, v.scale, v.force, time.Since(v.t0).Milliseconds(), head)
	if err != nil {
		log.Print(err, ", перехожу на картинки")
		v.close()
		v.broken = true
		return
	}
	if b == nil { // кодек пропустил кадр, чтобы удержать скорость
		v.still--
		return
	}
	v.force = false
	if key {
		b[5] = 1
	}
	s.sendFrame(v.seq, b, key, true)
}

// update запоминает кадр и сообщает, отличается ли он от прошлого.
func (v *video) update(f *Frame) (changed bool) {
	n := f.W * 4
	for y := 0; y < f.H; y++ {
		a, p := f.Pix[y*f.Stride:][:n], v.prev.Pix[y*v.prev.Stride:][:n]
		if !bytes.Equal(a, p) {
			changed = true
			copy(p, a)
		}
	}
	return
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
	case "hello":
		s.mu.Lock()
		s.video = m.H264
		s.ready = true
		s.mu.Unlock()
	case "keyframe":
		s.mu.Lock()
		s.refresh = true
		clear(s.inflight)
		s.mu.Unlock()
	case "compat":
		s.mu.Lock()
		s.compat, s.refresh = m.D, true
		s.mu.Unlock()
	case "mode":
		s.mu.Lock()
		s.mode = m.Mode
		s.rate.limits(m.Mode)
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
