package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const programExe = "NoSanctions.exe"

// archiveLooksRight — в архиве есть и сама программа, и папка MainApp (то есть архив целый).
func archiveLooksRight(path string) bool {
	z, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer z.Close()
	var exe, main bool
	for _, f := range z.File {
		n := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasSuffix(n, "/"+programExe) || n == programExe {
			exe = true
		}
		if strings.Contains(n, "MainApp/") {
			main = true
		}
	}
	return exe && main
}

// findProgramZip ищет в папках (Загрузки, Рабочий стол) самый свежий архив с программой.
func findProgramZip(dirs []string) string {
	type cand struct {
		path string
		mod  int64
	}
	var cs []cand
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := strings.ToLower(e.Name())
			if e.IsDir() || !strings.HasSuffix(n, ".zip") {
				continue
			}
			if !strings.Contains(n, "windows") && !strings.Contains(n, "nosanctions") && !strings.Contains(n, "nosanctions") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			p := filepath.Join(d, e.Name())
			if archiveLooksRight(p) {
				cs = append(cs, cand{p, info.ModTime().Unix()})
			}
		}
	}
	if len(cs) == 0 {
		return ""
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].mod > cs[j].mod })
	return cs[0].path
}

// extractProgramZip распаковывает архив в папку рядом с ним и возвращает путь к программе внутри.
func extractProgramZip(zpath string) (string, error) {
	z, err := zip.OpenReader(zpath)
	if err != nil {
		return "", err
	}
	defer z.Close()
	dest := strings.TrimSuffix(zpath, filepath.Ext(zpath))
	if _, err := os.Stat(dest); err == nil {
		dest += "-распаковано"
	}
	root := filepath.Clean(dest) + string(os.PathSeparator)
	var exe string
	for _, f := range z.File {
		target := filepath.Join(dest, filepath.FromSlash(strings.ReplaceAll(f.Name, "\\", "/")))
		if !strings.HasPrefix(target, root) { // защита от путей вида ../
			return "", fmt.Errorf("в архиве странный путь: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode()|0o644)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		if filepath.Base(target) == programExe {
			exe = target
		}
	}
	if exe == "" {
		return "", fmt.Errorf("в архиве нет программы")
	}
	return exe, nil
}
