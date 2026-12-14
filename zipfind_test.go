package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func mkZip(t *testing.T, path string, names ...string) {
	f, _ := os.Create(path)
	w := zip.NewWriter(f)
	for _, n := range names {
		fw, _ := w.Create(n)
		fw.Write([]byte("x"))
	}
	w.Close()
	f.Close()
}

func TestFindAndExtractZip(t *testing.T) {
	d := t.TempDir()
	mkZip(t, filepath.Join(d, "other.zip"), "a.txt")
	good := filepath.Join(d, "nosanctions-1.4.21-windows.zip")
	mkZip(t, good, "nosanctions-1.4.21-windows/NoSanctions.exe", "nosanctions-1.4.21-windows/MainApp/x.bin")
	if p := findProgramZip([]string{d}); p != good {
		t.Fatalf("found %q", p)
	}
	exe, err := extractProgramZip(good)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "MainApp", "x.bin")); err != nil {
		t.Fatal("MainApp не распаковался")
	}
	bad := filepath.Join(d, "evil-windows.zip")
	mkZip(t, bad, "../evil.txt")
	if _, err := extractProgramZip(bad); err == nil {
		t.Fatal("путь ../ должен отклоняться")
	}
}
