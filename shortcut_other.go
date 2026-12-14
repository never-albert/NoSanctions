//go:build !windows

package main

import "errors"

func createDesktopShortcut() error {
	return errors.New("ярлык на рабочий стол создаётся только в Windows")
}
