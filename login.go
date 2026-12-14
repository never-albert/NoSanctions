package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Вход в Apple ID одним заходом (Mac и Linux).
//
// Раньше программа входила дважды: «почта + пароль» → Apple присылает код → вход заново уже с кодом.
// Второй вход Apple считает новой попыткой и присылает новый код, а введённый человеком перестаёт
// действовать. Поэтому ipatool запускается в псевдотерминале как в Терминале: он спрашивает пароль,
// затем в том же процессе спрашивает код и ждёт — программа держит этот вход открытым,
// пока человек вводит код, и передаёт код туда же.

type loginSession struct {
	email string
	stdin io.WriteCloser
	mu    sync.Mutex
	out   strings.Builder
	done  chan struct{}
	kill  func()
}

func (l *loginSession) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return cleanLine(l.out.String())
}

// raw — вывод с переводами строк (для выжимки ответов Apple: по строкам видно, где кончается адрес).
func (l *loginSession) raw() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return reANSI.ReplaceAllString(l.out.String(), "")
}

func (l *loginSession) exited() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// waitFor ждёт, пока в выводе после позиции from появится одна из строк, или пока процесс не завершится.
func (l *loginSession) waitFor(d time.Duration, from int, subs ...string) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		t := strings.ToLower(l.text())
		if from < len(t) {
			for _, s := range subs {
				if strings.Contains(t[from:], s) {
					return true
				}
			}
		}
		if l.exited() {
			return false
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

func interactiveLoginSupported() bool {
	if runtime.GOOS == "windows" || os.Getenv("NOSANCTIONS_NO_TTY") != "" {
		return false
	}
	w, _ := ttyWrap("x", nil)
	return w != "x"
}

// LoginStart начинает вход. Если Apple просит код — возвращает NeedCode и открытую сессию.
func (t *Tools) LoginStart(parent context.Context, email, password string) (*loginSession, LoginResult) {
	l, res := t.loginStart(parent, email, password, true)
	if l == nil && !res.OK && reUnknownOpt.MatchString(res.Error) {
		return t.loginStart(parent, email, password, false) // старый ipatool без --debug
	}
	return l, res
}

func (t *Tools) loginStart(parent context.Context, email, password string, debug bool) (*loginSession, LoginResult) {
	addSecret(password) // до конца входа: терминал может повторить пароль в выводе
	go func() { time.Sleep(7 * time.Minute); dropSecret(password) }()
	// --debug: ipatool показывает ответ Apple целиком — по нему отличаем неверный пароль от запроса кода.
	// Этот вывод никуда не записывается: в нём служебные данные входа.
	args := []string{"auth", "login", "-e", email}
	if debug {
		args = append(args, "--debug")
	}
	wbin, wargs := ttyWrap(t.Ipatool, args)
	ctx, cancel := context.WithTimeout(parent, 6*time.Minute) // на ввод кода — с запасом
	cmd := t.command(ctx, "", wbin, wargs...)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, LoginResult{Error: err.Error()}
	}
	l := &loginSession{email: email, stdin: in, done: make(chan struct{}), kill: cancel}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, LoginResult{Error: err.Error()}
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				l.mu.Lock()
				l.out.Write(buf[:n])
				l.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { _ = cmd.Wait(); pw.Close(); close(l.done); cancel() }()

	began := time.Now()
	hide := func(res LoginResult) LoginResult { // на случай, если терминал отобразил введённый пароль
		res.Error = strings.ReplaceAll(res.Error, password, "•••")
		return res
	}
	if !l.waitFor(30*time.Second, 0, "password") {
		l.kill()
		<-l.done
		if strings.TrimSpace(l.text()) == "" {
			return nil, LoginResult{Error: "no response", Hint: noAppleAnswer}
		}
		logDigest("Mac, до пароля", l.raw(), time.Since(began))
		return nil, hide(t.loginOutcome(email, l.text(), false))
	}
	_, _ = io.WriteString(in, password+"\n")
	sent := time.Now()
	mark, rmark := len(l.text()), len(l.raw())
	if l.waitFor(90*time.Second, mark, "2fa code", "auth code", "two-factor") && !l.exited() {
		// Apple отвечает «BadLogin» и на неверный пароль, и на «нужен код». Разница — в поле failureType:
		// при запросе кода оно пустое, при неверном пароле заполнено.
		logDigest("Mac, после пароля: Apple просит код", l.raw()[rmark:], time.Since(sent))
		ft, cm := appleFailure(l.text()[mark:])
		logf("вход: Apple просит код (failureType=%q, сообщение=%q)", ft, cm)
		if ft != "" || badPassMsg.MatchString(cm) {
			l.kill()
			<-l.done
			return nil, LoginResult{Error: "Bad login", Hint: wrongPassword}
		}
		return l, LoginResult{NeedCode: true}
	}
	if !l.exited() { // Apple так и не ответила за 90 секунд
		l.kill()
		<-l.done
		logDigest("Mac, после пароля: Apple не ответила", l.raw()[rmark:], time.Since(sent))
		return nil, LoginResult{Error: "no response", Hint: noAppleAnswer}
	}
	<-l.done
	logDigest("Mac, после пароля: вход завершился", l.raw()[rmark:], time.Since(sent))
	return nil, hide(t.loginOutcome(email, l.text(), false))
}

// LoginCode передаёт код в открытый вход и ждёт результата.
func (t *Tools) LoginCode(ctx context.Context, l *loginSession, code string) LoginResult {
	if l.exited() {
		return LoginResult{Error: "Вход прервался — Apple ждёт код только несколько минут. Нажми «Войти заново»."}
	}
	mark, rmark := len(l.text()), len(l.raw())
	sent := time.Now()
	_, _ = io.WriteString(l.stdin, code+"\n")
	select {
	case <-l.done:
	case <-ctx.Done(): // человек нажал «Отменить»
		l.kill()
		<-l.done
		return LoginResult{Error: "cancelled", Hint: "Вход отменён."}
	case <-time.After(2 * time.Minute):
		l.kill()
		<-l.done
	}
	out := l.text()
	if mark < len(out) {
		out = out[mark:]
	}
	out = strings.ReplaceAll(out, code, "") // терминал повторяет введённый код
	if r := l.raw(); rmark <= len(r) {
		logDigest("Mac, после кода", r[rmark:], time.Since(sent))
	}
	return t.loginOutcome(l.email, out, true)
}

// loginOutcome проверяет вход по факту: ipatool видит вошедший аккаунт.
func (t *Tools) loginOutcome(email, out string, withCode bool) LoginResult {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Вход по алиасу (l***@icloud.com): Apple возвращает основную почту аккаунта, она не совпадает с введённой.
	// Тогда верим самому ipatool: в его ответе о входе есть success=true.
	if acc := t.AuthInfo(ctx); acc.LoggedIn && (strings.EqualFold(acc.Email, email) || reLoginSuccess.MatchString(out)) {
		_ = os.MkdirAll(ipatoolHome(), 0o700)
		_ = os.WriteFile(filepath.Join(ipatoolHome(), "login"), nil, 0o600)
		_, _, _ = t.Run(ctx, "", t.Ipatool, "kbsync", "--refresh")
		return LoginResult{OK: true}
	}
	msg := lastLines(filterErrLines(out), 3)
	if msg == "" {
		return LoginResult{Error: "no response", Hint: noAppleAnswer}
	}
	return LoginResult{Error: msg}
}

var reLoginSuccess = regexp.MustCompile(`(?m)\bINF\b.*\bsuccess=true\b`)

var reErrLine = regexp.MustCompile(`(?i)^(error|err\b)|bad login|failed|rejected|unrecognized`)

var (
	reFailureType = regexp.MustCompile(`failureType(?:</key>\s*<string>|"\s*[:=]\s*"|\s*[:=]\s*)([^<"\n,}]*)`)
	reCustomerMsg = regexp.MustCompile(`customerMessage(?:</key>\s*<string>|"\s*[:=]\s*"|\s*[:=]\s*)([^<"\n}]*)`)
	badPassMsg    = regexp.MustCompile(`(?i)incorrect|неправильн|неверн`)
)

// appleFailure достаёт из ответа Apple (вывод --debug) последние failureType и customerMessage.
func appleFailure(out string) (string, string) {
	last := func(re *regexp.Regexp) string {
		m := re.FindAllStringSubmatch(out, -1)
		if len(m) == 0 {
			return ""
		}
		return strings.TrimSpace(m[len(m)-1][1])
	}
	return last(reFailureType), last(reCustomerMsg)
}

// filterErrLines оставляет только строки с ошибкой: в выводе --debug служебные данные входа.
func filterErrLines(out string) string {
	var errs []string
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if reErrLine.MatchString(ln) && len(ln) < 300 {
			errs = append(errs, ln)
		}
	}
	return strings.Join(errs, "\n")
}

// неизвестный параметр командной строки — точная фраза ipatool/CLI11, а не любое «unknown» в ответе Apple
var reUnknownOpt = regexp.MustCompile(`(?i)(unknown|unrecognized|invalid) (option|argument|flag)|following arguments were not expected|run with --help`)

const (
	wrongPassword = "Неверный пароль Apple ID — Apple его не приняла, поэтому и код не придёт. Проверь раскладку и Caps Lock (нажми на глазик, чтобы увидеть пароль) или войди с этим паролем на icloud.com."
	noAppleAnswer = "Apple не ответила на вход. Обычно дело в интернете: у части провайдеров связь с сервером входа Apple идёт плохо. Попробуй другой интернет — например, раздай с телефона — или включи VPN и войди снова. После входа VPN можно выключить."
)
