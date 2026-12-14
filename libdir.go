package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

var pickBusy atomic.Bool // окно выбора папки уже открыто — второе не открываем

// appsDir — где сейчас лежит библиотека IPA.
func (s *Server) appsDir() string {
	s.appsMu.RLock()
	defer s.appsMu.RUnlock()
	return s.apps
}

func (s *Server) defaultAppsDir() string {
	return filepath.Join(s.dataDir, "Моя библиотека IPA")
}

// pickFolder — системное окно «Выбрать папку». Пустая строка — человек отменил.
func pickFolder(ctx context.Context, start string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// окно-владелец «поверх всех» — иначе выбор папки появляется позади программы и кажется, что ничего не происходит
		ps := `Add-Type -AssemblyName System.Windows.Forms; [Console]::OutputEncoding=[Text.Encoding]::UTF8; ` +
			`$o=New-Object System.Windows.Forms.Form; $o.TopMost=$true; $o.ShowInTaskbar=$false; $o.StartPosition='CenterScreen'; $o.Opacity=0; $o.Width=1; $o.Height=1; $o.Show(); $o.Activate(); ` +
			`$d=New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description='Куда складывать файлы .ipa'; $d.ShowNewFolderButton=$true; ` +
			`if($d.ShowDialog($o) -eq 'OK'){Write-Output $d.SelectedPath}; $o.Close()`
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", ps)
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "Куда складывать файлы .ipa")`)
	default:
		if _, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, "zenity", "--file-selection", "--directory", "--title=Куда складывать файлы .ipa")
		} else if _, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.CommandContext(ctx, "kdialog", "--getexistingdirectory", start)
		} else {
			return "", fmt.Errorf("в системе нет окна выбора папки")
		}
	}
	hideWindow(cmd)
	out, err := cmd.Output()
	p := strings.TrimSpace(string(out))
	if err != nil && p == "" {
		return "", nil // отмена (osascript/zenity в этом случае возвращают ошибку)
	}
	return strings.TrimRight(p, "/\\") + func() string {
		if runtime.GOOS == "windows" && len(p) == 3 { // «D:\» — корень диска
			return "\\"
		}
		return ""
	}(), nil
}

// moveFile переносит файл; между дисками — копированием.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		in.Close()
		return err
	}
	_, err = io.Copy(out, in)
	in.Close()
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Remove(src)
}

// setAppsDir меняет папку библиотеки и (по желанию) переносит туда уже скачанные файлы.
// Возвращает, сколько файлов перенесено.
func (s *Server) setAppsDir(dir string, move bool) (int, error) {
	if s.jobs.Active(func(j *Job) bool { return j.Kind == "download" || j.Kind == "install" }) != nil {
		return 0, fmt.Errorf("Сейчас идёт загрузка или установка. Дождись конца и повтори.")
	}
	dir = filepath.Clean(dir)
	old := s.appsDir()
	if dir == old {
		return 0, nil
	}
	if !writable(dir) {
		return 0, fmt.Errorf("В эту папку нельзя записывать. Выбери другую.")
	}
	moved := 0
	if move {
		entries, _ := os.ReadDir(old)
		for _, e := range entries {
			n := e.Name()
			if e.IsDir() || strings.HasPrefix(n, ".") || !strings.EqualFold(filepath.Ext(n), ".ipa") {
				continue
			}
			dst := filepath.Join(dir, n)
			if _, err := os.Stat(dst); err == nil {
				continue // такой файл там уже есть — не затираем
			}
			if err := moveFile(filepath.Join(old, n), dst); err != nil {
				logf("не перенёс %s: %v", mask(n), err)
				continue
			}
			moved++
		}
	}
	s.appsMu.Lock()
	s.apps = dir
	s.appsMu.Unlock()
	s.lib.mu.Lock()
	s.lib.dir = dir
	s.lib.mu.Unlock()
	custom := dir
	if dir == filepath.Clean(s.defaultAppsDir()) {
		custom = ""
	}
	s.settings.Update(func(x *Settings) { x.LibraryDir = custom })
	logf("папка библиотеки: %s, перенесено файлов: %d", mask(dir), moved)
	return moved, nil
}

// /api/library-dir:  GET — где лежит; POST {action:"pick"|"reset", move:bool}
func (s *Server) handleLibraryDir(w http.ResponseWriter, r *http.Request) {
	resp := func(extra map[string]interface{}) {
		m := map[string]interface{}{"dir": s.appsDir(), "default": s.appsDir() == s.defaultAppsDir()}
		for k, v := range extra {
			m[k] = v
		}
		writeJSON(w, m)
	}
	if r.Method != http.MethodPost {
		resp(nil)
		return
	}
	var in struct {
		Action string `json:"action"`
		Dir    string `json:"dir"`
		Move   bool   `json:"move"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	var target string
	switch in.Action {
	case "reset":
		target = s.defaultAppsDir()
	case "pick":
		if !pickBusy.CompareAndSwap(false, true) {
			resp(map[string]interface{}{"error": "Окно выбора папки уже открыто — найди его на панели задач."})
			return
		}
		defer pickBusy.Store(false)
		p, err := pickFolder(r.Context(), s.appsDir())
		if err != nil {
			resp(map[string]interface{}{"error": err.Error()})
			return
		}
		if p == "" {
			resp(map[string]interface{}{"cancelled": true})
			return
		}
		resp(map[string]interface{}{"picked": p}) // только выбор: перенос — отдельным запросом, чтобы окно сразу показало процесс
		return
	case "set":
		if in.Dir == "" {
			resp(map[string]interface{}{"error": "папка не выбрана"})
			return
		}
		target = in.Dir
	default:
		resp(map[string]interface{}{"error": "неизвестное действие"})
		return
	}
	n, err := s.setAppsDir(target, in.Move)
	if err != nil {
		resp(map[string]interface{}{"error": err.Error()})
		return
	}
	resp(map[string]interface{}{"moved": n})
}
