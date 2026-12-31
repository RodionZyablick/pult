//go:build !h264

package main

import "errors"

type duplicator struct{}

func openDuplicator(Display) (*duplicator, error) { return nil, errors.New("сборка без DXGI") }
func (*duplicator) grab(*Frame) int               { return -1 }
func (*duplicator) close()                        {}
