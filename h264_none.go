//go:build !h264

package main

// Сборка без видеокодека: экран передаётся картинками JPEG.

import "errors"

const haveH264 = false

type videoEncoder struct{ w, h int }

func newVideoEncoder(w, h, fps, bps int) (*videoEncoder, error) {
	return nil, errors.New("нет H.264")
}
func (e *videoEncoder) rate(fps, bps int) {}
func (e *videoEncoder) close()            {}
func (e *videoEncoder) encode(*Frame, int, bool, int64, []byte) ([]byte, bool, error) {
	return nil, false, errors.New("нет H.264")
}
