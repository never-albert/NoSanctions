package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUserDirsMigrates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("NOSANCTIONS_DATA", "")
	old := filepath.Join(home, "Documents", "NoSanctions")
	_ = os.MkdirAll(filepath.Join(old, "Моя библиотека IPA"), 0o755)
	_ = os.WriteFile(filepath.Join(old, "Моя библиотека IPA", "a.ipa"), []byte("x"), 0o644)
	data, _ := userDirs()
	if data != filepath.Join(home, "NoSanctions") {
		t.Fatalf("data=%s", data)
	}
	if _, err := os.Stat(filepath.Join(data, "Моя библиотека IPA", "a.ipa")); err != nil || dirExists(old) {
		t.Fatal("не перенеслось")
	}
}
