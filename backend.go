package main

import "image"

// Display — монитор в координатах виртуального рабочего стола.
type Display struct{ X, Y, W, H int }

// Capturer снимает экран. Используется только из одной горутины,
// закреплённой за потоком ОС.
type Capturer interface {
	Displays() []Display
	Capture(d Display) (*image.RGBA, error) // буфер переиспользуется
	Cursor() (x, y int, ok bool)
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
