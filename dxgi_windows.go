//go:build h264

package main

/*
#include "dxgi_windows.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type duplicator struct{ p unsafe.Pointer }

func openDuplicator(d Display) (*duplicator, error) {
	var e C.long
	p := C.pult_dup_open(C.int(d.X), C.int(d.Y), C.int(d.W), C.int(d.H), &e)
	if p == nil {
		return nil, fmt.Errorf("DXGI: 0x%08X", uint32(e))
	}
	return &duplicator{p}, nil
}

func (d *duplicator) grab(f *Frame) int {
	return int(C.pult_dup_grab(d.p, (*C.uint8_t)(&f.Pix[0]), C.int(f.Stride)))
}
func (d *duplicator) close() { C.pult_dup_close(d.p) }
