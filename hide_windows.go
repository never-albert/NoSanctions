//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// На Windows не показываем чёрные окна консоли для каждой утилиты.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func openURL(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// Запуск прямо из zip: Windows распаковывает во временную папку только сам exe,
// без папок MainApp и Files — программа не заработает. Просим сначала распаковать архив.
func startupChecks() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	low := strings.ToLower(exe)
	tmp := strings.ToLower(os.TempDir())
	inZip := (strings.HasPrefix(low, tmp) && strings.Contains(low, ".zip")) || strings.Contains(low, `\temp\7zo`) || strings.Contains(low, `\temp\rar$`)
	if !inZip {
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "MainApp")); err == nil {
			return
		}
	}
	rescueFromZip()
	os.Exit(1)
}

// rescueFromZip: человек запустил программу из архива или вытащил один exe на рабочий стол.
// Ищем скачанный архив и предлагаем распаковать его сами — и запускаем уже правильную копию.
func rescueFromZip() {
	home, _ := os.UserHomeDir()
	dirs := []string{filepath.Join(home, "Downloads"), filepath.Join(home, "Desktop")}
	if z := findProgramZip(dirs); z != "" {
		if askYesNo("NoSanctions", "Программа не запускается отдельно от своих файлов — один «NoSanctions.exe» из архива вытаскивать нельзя.\n\nЯ нашёл скачанный архив:\n"+z+"\n\nРаспаковать его сам и запустить правильную копию?") {
			exe, err := extractProgramZip(z)
			if err != nil {
				msgBox("NoSanctions", "Не получилось распаковать: "+err.Error()+"\n\nРаспакуй архив вручную: правой кнопкой → «Извлечь всё…».")
				return
			}
			_ = exec.Command(exe).Start()
		}
		return
	}
	if askYesNo("NoSanctions", "Программа не запускается отдельно от своих файлов — один «NoSanctions.exe» из архива вытаскивать нельзя.\n\nСделай так: правой кнопкой по скачанному архиву → «Извлечь всё…» → «Извлечь». Потом открой распакованную папку и запусти «NoSanctions.exe» оттуда.\n\nОткрыть папку «Загрузки»?") {
		_ = exec.Command("explorer", filepath.Join(home, "Downloads")).Start()
	}
}

func askYesNo(title, text string) bool {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x24|0x10000) // Да/Нет, вопрос, поверх
	return r == 6
}

func msgBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x30)
}
