//go:build !linux && !windows

package main

import "errors"

const injectorSupported = false

func openInjector(_, _ int) (Injector, error) {
	return nil, errors.New("remote control isn't supported on this system yet")
}
