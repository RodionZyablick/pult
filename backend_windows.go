package main

import (
	"errors"
	"log"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pOpenInputDesktop    = user32.NewProc("OpenInputDesktop")
	pSetThreadDesktop    = user32.NewProc("SetThreadDesktop")
	pCloseDesktop        = user32.NewProc("CloseDesktop")
	pGetUserObjectInfo   = user32.NewProc("GetUserObjectInformationW")
	pSetDpiCtx           = user32.NewProc("SetProcessDpiAwarenessContext")
	pEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	pGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	pGetCursorInfo       = user32.NewProc("GetCursorInfo")
	pLoadCursor          = user32.NewProc("LoadCursorW")
	pSendInput           = user32.NewProc("SendInput")
	pMapVirtualKey       = user32.NewProc("MapVirtualKeyW")
	pLockWorkStation     = user32.NewProc("LockWorkStation")
	pGetDC               = user32.NewProc("GetDC")
	pReleaseDC           = user32.NewProc("ReleaseDC")
	pOpenClipboard       = user32.NewProc("OpenClipboard")
	pCloseClipboard      = user32.NewProc("CloseClipboard")
	pEmptyClipboard      = user32.NewProc("EmptyClipboard")
	pSetClipboardData    = user32.NewProc("SetClipboardData")
	pGetClipboardData    = user32.NewProc("GetClipboardData")
	pCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	pSelectObject        = gdi32.NewProc("SelectObject")
	pDeleteObject        = gdi32.NewProc("DeleteObject")
	pDeleteDC            = gdi32.NewProc("DeleteDC")
	pBitBlt              = gdi32.NewProc("BitBlt")
	pGdiFlush            = gdi32.NewProc("GdiFlush")
	pGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	pGlobalFree          = kernel32.NewProc("GlobalFree")
	pGlobalLock          = kernel32.NewProc("GlobalLock")
	pGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	pGlobalSize          = kernel32.NewProc("GlobalSize")
)

func platformInit() { pSetDpiCtx.Call(^uintptr(3)) } // PER_MONITOR_AWARE_V2 = -4

// threadDesktop держит текущий поток на том рабочем столе, который видит
// пользователь: обычном, экране блокировки или запросе UAC.
type threadDesktop struct {
	h    uintptr
	name string
}

// sync возвращает true, если стол сменился.
func (t *threadDesktop) sync() bool {
	h, _, _ := pOpenInputDesktop.Call(0, 0, 0x01FF)
	if h == 0 {
		return false
	}
	var buf [128]uint16
	var n uint32
	pGetUserObjectInfo.Call(h, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n)))
	name := windows.UTF16ToString(buf[:])
	if t.h != 0 && name == t.name {
		pCloseDesktop.Call(h)
		return false
	}
	if ok, _, _ := pSetThreadDesktop.Call(h); ok == 0 {
		pCloseDesktop.Call(h)
		return false
	}
	if t.h != 0 {
		pCloseDesktop.Call(t.h)
	}
	t.h, t.name = h, name
	return true
}

type rect struct{ L, T, R, B int32 }

var monCB = syscall.NewCallback(func(m, dc uintptr, r *rect, out *[]Display) uintptr {
	*out = append(*out, Display{int(r.L), int(r.T), int(r.R - r.L), int(r.B - r.T)})
	return 1
})

type winCap struct {
	desk   threadDesktop
	dc     uintptr
	bmp    uintptr
	old    uintptr
	bits   unsafe.Pointer
	w, h   int
	img    *Frame
	mons   []Display
	monsAt time.Time

	compat  bool
	dup     *duplicator
	dupOf   Display
	dupTry  time.Time
	dupLive bool // от DXGI уже пришёл хотя бы один кадр
	dupErr  string
}

func newCapturer() Capturer { return &winCap{} }

func (c *winCap) Displays() []Display {
	if c.desk.sync() { // экран блокировки или UAC: захват надо открыть заново
		c.closeDup()
		c.dupTry = time.Time{}
	}
	if time.Since(c.monsAt) < time.Second && len(c.mons) > 0 {
		return c.mons
	}
	ds := new([]Display)
	pEnumDisplayMonitors.Call(0, 0, monCB, uintptr(unsafe.Pointer(ds)))
	// Основной монитор (в точке 0,0) всегда первый.
	for i, d := range *ds {
		if d.X == 0 && d.Y == 0 {
			(*ds)[0], (*ds)[i] = (*ds)[i], (*ds)[0]
		}
	}
	c.mons, c.monsAt = *ds, time.Now()
	return c.mons
}

func (c *winCap) free() {
	if c.dc != 0 {
		pSelectObject.Call(c.dc, c.old)
		pDeleteObject.Call(c.bmp)
		pDeleteDC.Call(c.dc)
		c.dc = 0
	}
}

func (c *winCap) Close() { c.closeDup(); c.free() }

func (c *winCap) closeDup() {
	if c.dup != nil {
		c.dup.close()
		c.dup, c.dupLive = nil, false
	}
}

func (c *winCap) SetCompat(v bool) {
	if v && !c.compat {
		c.closeDup()
	}
	c.compat = v
}

func (c *winCap) Method() string {
	if c.dupLive {
		return "DXGI"
	}
	return "GDI"
}

// Capture берёт кадр у видеокарты, а если она не отдаёт, снимает экран через GDI.
func (c *winCap) Capture(d Display) (*Frame, bool, error) {
	if c.img == nil || c.img.W != d.W || c.img.H != d.H {
		c.img = newFrame(d.W, d.H)
		c.closeDup()
	}
	if c.dup != nil && c.dupOf != d {
		c.closeDup()
		c.dupTry = time.Time{}
	}
	if !c.compat && c.dup == nil && time.Since(c.dupTry) > 2*time.Second {
		c.dupTry = time.Now()
		dup, err := openDuplicator(d)
		if err == nil {
			c.dup, c.dupOf, c.dupErr = dup, d, ""
		} else if e := err.Error(); e != c.dupErr {
			c.dupErr = e
			log.Print(e, ", снимаю экран через GDI")
		}
	}
	if c.dup != nil {
		switch c.dup.grab(c.img) {
		case 1:
			c.dupLive = true
			return c.img, true, nil
		case 0:
			if c.dupLive {
				return c.img, false, nil
			}
		default:
			c.closeDup()
			c.dupTry = time.Time{}
		}
	}
	return c.gdi(d)
}

func (c *winCap) alloc(screen uintptr, w, h int) error {
	c.free()
	dc, _, _ := pCreateCompatibleDC.Call(screen)
	if dc == 0 {
		return errors.New("CreateCompatibleDC")
	}
	bi := struct {
		Size         uint32
		W, H         int32
		Planes, Bits uint16
		Compression  uint32
		SizeImage    uint32
		XPPM, YPPM   int32
		Used, Import uint32
		Colors       uint32
	}{Size: 40, W: int32(w), H: -int32(h), Planes: 1, Bits: 32}
	bmp, _, _ := pCreateDIBSection.Call(screen, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&c.bits)), 0, 0)
	if bmp == 0 {
		pDeleteDC.Call(dc)
		return errors.New("CreateDIBSection")
	}
	c.old, _, _ = pSelectObject.Call(dc, bmp)
	c.dc, c.bmp, c.w, c.h = dc, bmp, w, h
	return nil
}

func (c *winCap) gdi(d Display) (*Frame, bool, error) {
	screen, _, _ := pGetDC.Call(0)
	if screen == 0 {
		return nil, false, errors.New("GetDC")
	}
	defer pReleaseDC.Call(0, screen)
	if c.dc == 0 || c.w != d.W || c.h != d.H {
		if err := c.alloc(screen, d.W, d.H); err != nil {
			return nil, false, err
		}
	}
	ok, _, err := pBitBlt.Call(c.dc, 0, 0, uintptr(d.W), uintptr(d.H), screen, uintptr(d.X), uintptr(d.Y), 0x00CC0020)
	if ok == 0 {
		c.free()
		return nil, false, err
	}
	pGdiFlush.Call()
	copy(c.img.Pix, unsafe.Slice((*byte)(c.bits), d.W*d.H*4))
	return c.img, true, nil
}

// Стандартные курсоры Windows и их имена в CSS.
var cursorNames = sync.OnceValue(func() map[uintptr]string {
	m := map[uintptr]string{}
	for id, n := range map[uintptr]string{32512: "default", 32513: "text", 32514: "wait", 32515: "crosshair", 32642: "nwse-resize",
		32643: "nesw-resize", 32644: "ew-resize", 32645: "ns-resize", 32646: "move", 32648: "not-allowed", 32649: "pointer", 32650: "progress"} {
		if h, _, _ := pLoadCursor.Call(0, id); h != 0 {
			m[h] = n
		}
	}
	return m
})

func (c *winCap) Cursor() (int, int, string, bool) {
	ci := struct {
		Size, Flags uint32
		Cursor      uintptr
		X, Y        int32
	}{}
	ci.Size = uint32(unsafe.Sizeof(ci))
	if ok, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok == 0 {
		return 0, 0, "", false
	}
	shape := cursorNames()[ci.Cursor]
	if ci.Flags&1 == 0 {
		shape = "none"
	} else if shape == "" {
		shape = "default"
	}
	return int(ci.X), int(ci.Y), shape, true
}

// winInput выполняет весь ввод в одном потоке, привязанном к активному столу.
type winInput struct{ ch chan func() }

func newInput() Input {
	w := &winInput{ch: make(chan func())}
	go func() {
		runtime.LockOSThread()
		var d threadDesktop
		for f := range w.ch {
			d.sync()
			f()
		}
	}()
	return w
}

func (w *winInput) do(f func()) {
	done := make(chan struct{})
	w.ch <- func() { defer close(done); f() }
	<-done
}

type mouseInput struct {
	Type        uint32
	_           uint32
	DX, DY      int32
	Data, Flags uint32
	Time        uint32
	Extra       uintptr
}

type keyInput struct {
	Type     uint32
	_        uint32
	VK, Scan uint16
	Flags    uint32
	Time     uint32
	Extra    uintptr
	_        [8]byte
}

func metric(i int) int { v, _, _ := pGetSystemMetrics.Call(uintptr(i)); return int(int32(v)) }

func (w *winInput) mouse(m mouseInput) {
	w.do(func() { pSendInput.Call(1, uintptr(unsafe.Pointer(&m)), unsafe.Sizeof(m)) })
}

func (w *winInput) Move(x, y int) {
	w.do(func() {
		vx, vy, vw, vh := metric(76), metric(77), metric(78), metric(79)
		if vw < 2 || vh < 2 {
			return
		}
		norm := func(v, n int) int32 { return int32((v*65536 + 32768) / n) }
		m := mouseInput{DX: norm(x-vx, vw), DY: norm(y-vy, vh), Flags: 0x0001 | 0x4000 | 0x8000}
		pSendInput.Call(1, uintptr(unsafe.Pointer(&m)), unsafe.Sizeof(m))
	})
}

func (w *winInput) Button(b int, down bool) {
	f := [3][2]uint32{{0x04, 0x02}, {0x40, 0x20}, {0x10, 0x08}}[b]
	i := 0
	if down {
		i = 1
	}
	w.mouse(mouseInput{Flags: f[i]})
}

func (w *winInput) Wheel(dx, dy int) {
	if dy != 0 {
		w.mouse(mouseInput{Data: uint32(int32(dy)), Flags: 0x0800})
	}
	if dx != 0 {
		w.mouse(mouseInput{Data: uint32(int32(dx)), Flags: 0x1000})
	}
}

func isExtended(vk uint16) bool {
	return vk >= 0x21 && vk <= 0x28 || vk >= 0x2C && vk <= 0x2E || vk == 0x5B || vk == 0x5D
}

func (w *winInput) Key(vk uint16, down bool) {
	w.do(func() {
		sc, _, _ := pMapVirtualKey.Call(uintptr(vk), 0)
		k := keyInput{Type: 1, VK: vk, Scan: uint16(sc)}
		if isExtended(vk) {
			k.Flags |= 1
		}
		if !down {
			k.Flags |= 2
		}
		pSendInput.Call(1, uintptr(unsafe.Pointer(&k)), unsafe.Sizeof(k))
	})
}

func (w *winInput) Text(s string) {
	for _, r := range s {
		switch r {
		case '\r':
			continue
		case '\n':
			pressCombo(w, []uint16{0x0D})
			continue
		case '\t':
			pressCombo(w, []uint16{0x09})
			continue
		}
		var ks []keyInput
		u := utf16.AppendRune(nil, r)
		for _, c := range u {
			ks = append(ks, keyInput{Type: 1, Scan: c, Flags: 4})
		}
		for _, c := range u {
			ks = append(ks, keyInput{Type: 1, Scan: c, Flags: 4 | 2})
		}
		w.do(func() { pSendInput.Call(uintptr(len(ks)), uintptr(unsafe.Pointer(&ks[0])), unsafe.Sizeof(ks[0])) })
	}
}

func openClipboard() bool {
	for i := 0; i < 20; i++ {
		if ok, _, _ := pOpenClipboard.Call(0); ok != 0 {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

// ptr превращает адрес памяти Windows в указатель.
func ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

func (w *winInput) SetClipboard(s string) (err error) {
	u, err := windows.UTF16FromString(crlf(s))
	if err != nil {
		return err
	}
	w.do(func() {
		if !openClipboard() {
			err = errors.New("буфер обмена занят")
			return
		}
		defer pCloseClipboard.Call()
		pEmptyClipboard.Call()
		h, _, _ := pGlobalAlloc.Call(2, uintptr(len(u)*2))
		p, _, _ := pGlobalLock.Call(h)
		if p == 0 {
			err = errors.New("нет памяти")
			return
		}
		copy(unsafe.Slice((*uint16)(ptr(p)), len(u)), u)
		pGlobalUnlock.Call(h)
		if ok, _, e := pSetClipboardData.Call(13, h); ok == 0 {
			pGlobalFree.Call(h)
			err = e
		}
	})
	return err
}

func (w *winInput) GetClipboard() (s string, err error) {
	w.do(func() {
		if !openClipboard() {
			err = errors.New("буфер обмена занят")
			return
		}
		defer pCloseClipboard.Call()
		h, _, _ := pGetClipboardData.Call(13)
		if h == 0 {
			return // в буфере не текст
		}
		p, _, _ := pGlobalLock.Call(h)
		if p == 0 {
			return
		}
		defer pGlobalUnlock.Call(h)
		n, _, _ := pGlobalSize.Call(h)
		s = windows.UTF16ToString(unsafe.Slice((*uint16)(ptr(p)), min(int(n/2), 1<<20)))
	})
	return
}

func (w *winInput) Lock() { w.do(func() { pLockWorkStation.Call() }) }

// CtrlAltDel может нажать только служба, поэтому просим её через событие.
func (w *winInput) CtrlAltDel() {
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windows.StringToUTF16Ptr(sasEvent))
	if err == nil {
		windows.SetEvent(h)
		windows.CloseHandle(h)
	}
}
