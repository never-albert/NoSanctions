//go:build windows

package main

import "syscall"

// allowForeground: Windows пускает «на передний план» только тот, кто недавно получил нажатие клавиши.
// Нажимаем и отпускаем Alt — тогда запущенное окно (Проводник) появляется поверх, а не мигает на панели задач.
func allowForeground() {
	p := syscall.NewLazyDLL("user32.dll").NewProc("keybd_event")
	const vkMenu, up = 0x12, 0x2
	p.Call(vkMenu, 0, 0, 0)
	p.Call(vkMenu, 0, up, 0)
}
