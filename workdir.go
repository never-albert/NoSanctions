package main

import (
	"os"
	"path/filepath"
	"sync"
)

func isASCII(s string) bool {
	for _, r := range s {
		if r > 126 {
			return false
		}
	}
	return true
}

var (
	workOnce sync.Once
	workPath string
)

// workDir — папка с «чистым» латинским путём для утилит ipatool и idevice*: если в имени пользователя Windows
// русские буквы (C:\Users\Иван\…), они могут не открыть файл. Подбираем безопасное место: Temp, его короткое имя, ProgramData, Public.
func workDir() string {
	workOnce.Do(func() {
		cands := []string{os.TempDir()}
		if sp := shortPath(os.TempDir()); sp != "" {
			cands = append(cands, sp)
		}
		if pd := os.Getenv("ProgramData"); pd != "" {
			cands = append(cands, filepath.Join(pd, "NoSanctions", "tmp"))
		}
		if pub := os.Getenv("PUBLIC"); pub != "" {
			cands = append(cands, filepath.Join(pub, "NoSanctions", "tmp"))
		}
		for _, c := range cands {
			if c != "" && isASCII(c) && writable(c) {
				workPath = c
				return
			}
		}
		workPath = os.TempDir()
		logf("не нашёл папку с латинским путём для утилит — работаю в %s", mask(workPath))
	})
	return workPath
}

// toolBase: где создавать временные файлы для утилит — в preferred, если путь латинский, иначе в workDir.
func toolBase(preferred string) string {
	if isASCII(preferred) {
		return preferred
	}
	return workDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
