package main

import "image"

// Display — монитор в координатах виртуального рабочего стола.
type Display struct{ X, Y, W, H int }

// Frame — снимок экрана в формате BGRX. Буфер переиспользуется.
type Frame struct {
	Pix          []byte
	W, H, Stride int
}

func newFrame(w, h int) *Frame { return &Frame{make([]byte, w*h*4), w, h, w * 4} }

func (f *Frame) rgba() *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, f.W, f.H))
	for i := 0; i+3 < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = f.Pix[i+2], f.Pix[i+1], f.Pix[i], 255
	}
	return m
}

// Capturer снимает экран. Используется только из одной горутины,
// закреплённой за потоком ОС.
type Capturer interface {
	Displays() []Display
	// Capture возвращает кадр и false, если изменений точно не было.
	Capture(d Display) (f *Frame, changed bool, err error)
	// Cursor возвращает положение и вид курсора (имя CSS).
	Cursor() (x, y int, shape string, ok bool)
	SetCompat(bool) // только совместимый способ захвата
	Method() string
	Close()
}

// Input управляет мышью, клавиатурой и буфером обмена.
type Input interface {
	Move(x, y int)
	Button(b int, down bool) // 0 левая, 1 средняя, 2 правая
	Wheel(dx, dy int)
	Key(vk uint16, down bool)
	Text(s string)
	SetClipboard(s string) error
	GetClipboard() (string, error)
	Lock()
	CtrlAltDel()
}
