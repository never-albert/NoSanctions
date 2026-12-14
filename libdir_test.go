package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetAppsDirMoves(t *testing.T) {
	root := t.TempDir()
	s := &Server{dataDir: root, cfgDir: filepath.Join(root, "cfg"), jobs: &Jobs{}}
	s.apps = s.defaultAppsDir()
	_ = os.MkdirAll(s.apps, 0o755)
	_ = os.MkdirAll(s.cfgDir, 0o755)
	s.settings = loadSettings(filepath.Join(s.cfgDir, "settings.json"))
	s.lib = loadLibIndex(s.apps, s.cfgDir)
	_ = os.WriteFile(filepath.Join(s.apps, "a.ipa"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(s.apps, "note.txt"), []byte("x"), 0o644)
	nd := filepath.Join(root, "D", "ipa")
	n, err := s.setAppsDir(nd, true)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := os.Stat(filepath.Join(nd, "a.ipa")); err != nil || s.appsDir() != nd || s.settings.Get().LibraryDir != nd {
		t.Fatal("не переехало")
	}
	if _, err := s.setAppsDir(s.defaultAppsDir(), true); err != nil || s.settings.Get().LibraryDir != "" {
		t.Fatal("сброс не сработал")
	}
	if _, err := os.Stat(filepath.Join(s.defaultAppsDir(), "a.ipa")); err != nil {
		t.Fatal("файл не вернулся")
	}
}
