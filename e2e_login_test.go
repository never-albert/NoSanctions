package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Поддельный ipatool: спрашивает пароль, отвечает «BadLogin» с пустым failureType (как при запросе кода),
// просит код и после него считает вход выполненным.
const fakeIpatool = `#!/bin/bash
state="$(dirname "$0")/logged"
if [ "$1 $2" = "auth info" ]; then
  if [ -f "$state" ]; then echo "success=true email=me@icloud.com name=Me storefront=US"; else echo "success=false"; fi
  exit 0
fi
if [ "$1 $2" = "auth login" ]; then
  printf 'Enter password: '; read pw
  sleep 1
  echo 'POST https://auth.itunes.apple.com/auth/v1/native/fast?guid=ABCDEF0123456789'
  echo 'HTTP/1.1 200'
  echo '<key>failureType</key><string></string><key>customerMessage</key><string>MZFinance.BadLogin.Configurator_message</string>'
  echo 'Enter 2FA code: '; read c
  touch "$state"; echo 'success=true'
  exit 0
fi
exit 0
`

func TestBackgroundLoginWithFakeIpatool(t *testing.T) {
	if _, err := os.Stat("/usr/bin/script"); err != nil || os.Getenv("NOSANCTIONS_NO_TTY") != "" {
		t.Skip("нет script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "ipatool")
	if err := os.WriteFile(bin, []byte(fakeIpatool), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	logDir = t.TempDir()
	lf, _ := os.Create(filepath.Join(logDir, "test.log"))
	logFile = lf
	defer func() { logFile = nil; lf.Close() }()

	s := &Server{tools: &Tools{BinDir: dir, Ipatool: bin}}
	id := s.loginBG.start("me@icloud.com", func(ctx context.Context) LoginResult {
		return s.runLogin(ctx, "me@icloud.com", "Secret12.", "")
	})
	if st := s.loginBG.status(id); !st.Running {
		t.Fatalf("вход должен идти в фоне: %+v", st)
	}
	st := waitDoneLong(t, &s.loginBG, id)
	if st.Result == nil || !st.Result.NeedCode {
		t.Fatalf("ждали запрос кода: %+v", st.Result)
	}
	id2 := s.loginBG.start("me@icloud.com", func(ctx context.Context) LoginResult {
		return s.runLogin(ctx, "me@icloud.com", "Secret12.", "123456")
	})
	st = waitDoneLong(t, &s.loginBG, id2)
	if st.Result == nil || !st.Result.OK {
		t.Fatalf("ждали успешный вход: %+v", st.Result)
	}
	data, _ := os.ReadFile(lf.Name())
	log := string(data)
	for _, want := range []string{"Apple: адрес https://auth.itunes.apple.com/auth/v1/native/fast", "Apple: ответ HTTP 200", `Apple: failureType=""`, "MZFinance.BadLogin.Configurator_message"} {
		if !strings.Contains(log, want) {
			t.Errorf("в журнале нет %q", want)
		}
	}
	for _, bad := range []string{"Secret12.", "ABCDEF0123456789", "123456"} {
		if strings.Contains(log, bad) {
			t.Errorf("в журнале лишнее: %q", bad)
		}
	}
	t.Log("\n" + log)
}

func waitDoneLong(t *testing.T, b *loginBG, id int64) LoginStatus {
	for i := 0; i < 400; i++ {
		if st := b.status(id); !st.Running {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("вход не завершился")
	return LoginStatus{}
}
