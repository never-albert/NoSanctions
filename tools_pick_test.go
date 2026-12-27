package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFindToolPicksNewestAndPrunes(t *testing.T) {
	dir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	for _, n := range []string{"ipatool-cpp-1.3.7-x" + ext, "ipatool-cpp-1.3.10-x" + ext, "ipatool-cpp-1.3.8-x" + ext, "ipatool-cpp-1.3.9-x" + ext + ".old", "idevice_id" + ext} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := filepath.Base(findTool(dir, "ipatool")); got != "ipatool-cpp-1.3.10-x"+ext {
		t.Fatalf("взят %s, а нужна самая новая версия 1.3.10", got)
	}
	pruneOldTools(dir, "ipatool")
	left, _ := filepath.Glob(filepath.Join(dir, "ipatool*"))
	if len(left) != 2 { // новая версия и отодвинутый .old
		t.Fatalf("после очистки осталось %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, "idevice_id"+ext)); err != nil {
		t.Fatal("чужие утилиты трогать нельзя")
	}
	if !fileVerLess("ipatool-cpp-1.3.7", "ipatool-cpp-1.3.8") || fileVerLess("ipatool-cpp-1.3.10", "ipatool-cpp-1.3.9") {
		t.Fatal("неверное сравнение версий")
	}
}
