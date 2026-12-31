//go:build h264

package main

/*
#cgo CPPFLAGS: -I${SRCDIR}/third_party/include
#cgo CXXFLAGS: -O3 -mssse3 -std=c++14
#cgo windows LDFLAGS: -L${SRCDIR}/third_party/windows -lopenh264 -ld3d11 -ldxgi -static -lstdc++ -lwinpthread
#cgo linux LDFLAGS: -L${SRCDIR}/third_party/linux -lopenh264 -lstdc++ -lpthread -lm
#include "h264.h"
*/
import "C"

import (
	"errors"
	"runtime"
	"unsafe"
)

const haveH264 = true

type videoEncoder struct {
	p    unsafe.Pointer
	w, h int
}

func newVideoEncoder(w, h, fps, bps int) (*videoEncoder, error) {
	th := min(max(runtime.NumCPU()/2, 1), 4)
	p := C.pult_enc_new(C.int(w), C.int(h), C.int(fps), C.int(bps), C.int(th))
	if p == nil {
		return nil, errors.New("не удалось запустить кодировщик H.264")
	}
	return &videoEncoder{p, w, h}, nil
}

func (e *videoEncoder) rate(fps, bps int) { C.pult_enc_rate(e.p, C.int(fps), C.int(bps)) }
func (e *videoEncoder) close()            { C.pult_enc_free(e.p) }

// encode дописывает сжатый кадр к head.
func (e *videoEncoder) encode(f *Frame, n int, idr bool, ms int64, head []byte) ([]byte, bool, error) {
	var out *C.uint8_t
	var l, key, i C.int
	if idr {
		i = 1
	}
	if rc := C.pult_enc_frame(e.p, (*C.uint8_t)(&f.Pix[0]), C.int(f.Stride), C.int(n), i, C.int64_t(ms), &out, &l, &key); rc != 0 {
		return nil, false, errors.New("ошибка кодирования H.264")
	}
	if l == 0 {
		return nil, false, nil
	}
	return append(head, unsafe.Slice((*byte)(out), int(l))...), key != 0, nil
}
