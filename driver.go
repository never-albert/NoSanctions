package main

// Драйвер для работы с iPhone.
// Windows: служба Apple Mobile Device Service (ставится с iTunes / «Устройства Apple»).
// Если её нет — скачиваем официальный установщик iTunes с сайта Apple, проверяем подпись Apple,
// достаём из него только драйвер (AppleMobileDeviceSupport64.msi) и запускаем установку.
// macOS: служба встроена в систему. Linux: нужен usbmuxd.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

const appleITunesURL = "https://www.apple.com/itunes/download/win64"

// Прямая ссылка на установщик iTunes для Windows с сервера Apple (дал автор): запасная, если общая ссылка не сработала,
// и подсказка человеку, если драйвер не встал — можно поставить iTunes обычным способом.
const appleITunesDirectURL = "https://secure-appldnld.apple.com/itunes12/001-80053-20210422-E8A3B28C-A3B2-11EB-BE07-CE1B67FC6302/iTunes64Setup.exe"

func (s *Server) driverCheck(ctx context.Context) Check {
	g := "Драйвер iPhone"
	switch runtime.GOOS {
	case "windows":
		// Служба называется по-разному (iTunes и «Устройства Apple» из Microsoft Store), а у части людей
		// стоит «stopped», хотя iPhone работает. Главный признак — iPhone виден: значит, драйвер в порядке.
		raw := driverState(ctx)
		if raw == "ok" {
			return Check{Group: g, Name: "Драйвер Apple Mobile Device", OK: true, Info: "Служба Apple Mobile Device работает"}
		}
		if s.tools.AnyDevice(ctx) {
			return Check{Group: g, Name: "Драйвер Apple Mobile Device", OK: true, Info: "iPhone виден — драйвер работает"}
		}
		state := "STOPPED"
		if raw == "missing" {
			state = ""
		} else {
			kickDriverStart() // драйвер стоит, но служба остановлена — запускаем сами
		}
		switch state {
		case "":
			return Check{Group: g, Name: "Драйвер Apple Mobile Device", Info: "Не установлен",
				Hint:   "Без него компьютер не видит iPhone. Нажми кнопку — программа скачает официальный драйвер с сайта Apple и установит только его, без iTunes.",
				Action: "install-driver"}
		default:
			return Check{Group: g, Name: "Драйвер Apple Mobile Device", Info: "Служба установлена, но не запущена (" + strings.ToLower(state) + ")",
				Hint:   "Перезагрузи компьютер. Если не поможет — переустанови драйвер кнопкой.",
				Action: "install-driver"}
		}
	case "darwin":
		return Check{Group: g, Name: "Служба usbmuxd", OK: true, Info: "Встроена в macOS"}
	default:
		if _, err := os.Stat("/var/run/usbmuxd"); err == nil {
			return Check{Group: g, Name: "Служба usbmuxd", OK: true, Info: "Работает"}
		}
		return Check{Group: g, Name: "Служба usbmuxd", Info: "Не запущена", Hint: "Установи и запусти: sudo apt install usbmuxd (или аналог для твоего дистрибутива)."}
	}
}

// driverStatus — состояние драйвера для мастера и плашки: ok / missing / stopped.
// Если iPhone виден, драйвер работает, даже когда служба Windows числится остановленной.
func (s *Server) driverStatus(ctx context.Context) string {
	st := driverState(ctx)
	if st != "ok" && s.tools != nil && s.tools.AnyDevice(ctx) {
		return "ok"
	}
	if st == "stopped" {
		kickDriverStart() // драйвер стоит, но служба остановлена — запускаем сами, в фоне
	}
	return st
}

var (
	svcMu        sync.Mutex
	svcBusy      bool
	svcLastTry   time.Time
	svcElevTried bool
	svcNames     = []string{"Apple Mobile Device Service", "AppleMobileDeviceService"}
)

// kickDriverStart: если служба Apple Mobile Device остановлена, один раз в полминуты пробуем запустить её в фоне.
func kickDriverStart() {
	if runtime.GOOS != "windows" {
		return
	}
	svcMu.Lock()
	if svcBusy || time.Since(svcLastTry) < 30*time.Second {
		svcMu.Unlock()
		return
	}
	svcBusy, svcLastTry = true, time.Now()
	svcMu.Unlock()
	go func() {
		defer func() { svcMu.Lock(); svcBusy = false; svcMu.Unlock() }()
		startDriverService(false)
	}()
}

// startDriverService запускает остановленную службу Apple Mobile Device. Сначала обычным способом,
// если не хватает прав — один раз просит разрешение администратора у Windows (force — даже если уже просили).
func startDriverService(force bool) bool {
	waitRunning := func(name string, d time.Duration) bool {
		end := time.Now().Add(d)
		for time.Now().Before(end) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			st := winServiceState(ctx, name)
			cancel()
			if st == "RUNNING" {
				return true
			}
			time.Sleep(700 * time.Millisecond)
		}
		return false
	}
	for _, name := range svcNames {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st := winServiceState(ctx, name)
		cancel()
		if st == "" {
			continue
		}
		if st == "RUNNING" {
			return true
		}
		c1, cancel1 := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(c1, "sc", "start", name)
		hideWindow(cmd)
		out, _ := cmd.CombinedOutput()
		cancel1()
		logf("запуск службы %s: %s", name, lastLines(strings.TrimSpace(string(out)), 2))
		if waitRunning(name, 8*time.Second) {
			logf("служба %s запущена", name)
			return true
		}
		svcMu.Lock()
		again := force || !svcElevTried
		svcElevTried = true
		svcMu.Unlock()
		if !again {
			continue
		}
		// прав не хватило (или служба отключена): просим у Windows разрешение администратора, включаем автозапуск и стартуем
		script := fmt.Sprintf(`Start-Process -FilePath cmd.exe -ArgumentList '/c sc config "%s" start= auto & sc start "%s"' -Verb RunAs -WindowStyle Hidden -Wait`, name, name)
		c2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
		ps := exec.CommandContext(c2, "powershell", "-NoProfile", "-Command", script)
		hideWindow(ps)
		_ = ps.Run()
		cancel2()
		if waitRunning(name, 8*time.Second) {
			logf("служба %s запущена с правами администратора", name)
			return true
		}
		logf("служба %s не запустилась", name)
	}
	return false
}

// driverState — только по службе Windows: ok / missing / stopped.
func driverState(ctx context.Context) string {
	// Служба называется по-разному: iTunes ставит «Apple Mobile Device Service»,
	// приложение «Устройства Apple» из Microsoft Store — «AppleMobileDeviceService».
	best := ""
	for _, name := range []string{"Apple Mobile Device Service", "AppleMobileDeviceService"} {
		switch winServiceState(ctx, name) {
		case "RUNNING":
			return "ok"
		case "":
		default:
			best = "stopped"
		}
	}
	if best == "" {
		// запасной способ: служба usbmuxd от Apple слушает порт 27015
		if c, err := net.DialTimeout("tcp", "127.0.0.1:27015", 700*time.Millisecond); err == nil {
			c.Close()
			return "ok"
		}
		return "missing"
	}
	return best
}

// winServiceState: RUNNING / STOPPED / … или "" если службы нет.
// Вывод sc на русской Windows переведён («СОСТОЯНИЕ»), поэтому ищем сами коды состояний.
func winServiceState(ctx context.Context, name string) string {
	cmd := exec.CommandContext(ctx, "sc", "query", name)
	hideWindow(cmd)
	out, _ := cmd.Output()
	text := strings.ToUpper(string(out))
	for _, st := range []string{"RUNNING", "START_PENDING", "STOP_PENDING", "STOPPED", "PAUSED"} {
		if strings.Contains(text, " "+st) {
			if st == "START_PENDING" {
				return "RUNNING"
			}
			return st
		}
	}
	return ""
}

func installDriver(c *JobCtl) (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("установка драйвера нужна только на Windows")
	}
	// драйвер уже стоит, а служба просто остановлена — достаточно её запустить, ничего качать не нужно
	{
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st := driverState(ctx)
		cancel()
		if st == "stopped" {
			c.Progress(-1, "Запускаю службу Apple Mobile Device… Подтверди запрос Windows, если он появится")
			if startDriverService(true) {
				return "Служба драйвера запущена. Переподключи iPhone.", nil
			}
			c.Log("Службу запустить не вышло — переустанавливаю драйвер")
		}
	}
	// установщик Windows спотыкается о русские буквы в пути — работаем в латинской папке
	tmp, err := os.MkdirTemp(toolBase(os.TempDir()), "nosanctions-driver-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	setup := filepath.Join(tmp, "iTunes64Setup.exe")

	// 1. Скачиваем официальный установщик только с серверов Apple
	c.Progress(-1, "Скачиваю драйвер с сайта Apple…")
	client := &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if !strings.HasSuffix(req.URL.Hostname(), "apple.com") {
			return fmt.Errorf("перенаправление на чужой сайт %s — отменено", req.URL.Hostname())
		}
		return nil
	}}
	resp, err := client.Get(appleITunesURL)
	if err != nil || resp.StatusCode != 200 {
		if resp != nil {
			resp.Body.Close()
		}
		c.Log("Общая ссылка Apple не сработала — беру прямую")
		resp, err = client.Get(appleITunesDirectURL)
	}
	if err != nil {
		return "", fmt.Errorf("не получилось скачать с сайта Apple: %v", err)
	}
	if resp.StatusCode != 200 || !strings.HasSuffix(resp.Request.URL.Hostname(), "apple.com") {
		resp.Body.Close()
		return "", fmt.Errorf("сайт Apple ответил %d", resp.StatusCode)
	}
	if err := saveBody(resp, setup, c); err != nil {
		return "", err
	}
	c.Log("Скачано с " + resp.Request.URL.Hostname())

	// 2. Проверяем цифровую подпись Apple
	c.Progress(-1, "Проверяю подпись Apple…")
	ps := exec.Command("powershell", "-NoProfile", "-Command",
		"$s=Get-AuthenticodeSignature -LiteralPath '"+setup+"'; \"$($s.Status)|$($s.SignerCertificate.Subject)\"")
	hideWindow(ps)
	sig, _ := ps.Output()
	sigText := strings.TrimSpace(string(sig))
	c.Log("Подпись: " + sigText)
	if !strings.HasPrefix(sigText, "Valid|") || !strings.Contains(sigText, "Apple Inc.") {
		return "", errors.New("у скачанного файла нет действительной подписи Apple — установка отменена")
	}

	// 3. Достаём только драйвер
	c.Progress(-1, "Распаковываю драйвер…")
	ext := exec.Command(setup, "/extract")
	ext.Dir = tmp
	hideWindow(ext)
	_ = ext.Run()
	msi := ""
	_ = filepath.Walk(tmp, func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.EqualFold(info.Name(), "AppleMobileDeviceSupport64.msi") {
			msi = p
		}
		return nil
	})

	// 4. Устанавливаем (Windows сама спросит разрешение администратора)
	c.Progress(-1, "Устанавливаю драйвер… Подтверди запрос Windows, если он появится")
	var inst *exec.Cmd
	msiLog := ""
	if msi != "" {
		msiLog = filepath.Join(tmp, "install.log")
		inst = exec.Command("msiexec", "/i", msi, "/passive", "/norestart", "/L*v", msiLog)
	} else {
		c.Log("Отдельный драйвер достать не вышло — запускаю полный установщик iTunes")
		inst = exec.Command(setup)
	}
	if err := inst.Run(); err != nil {
		var ee *exec.ExitError
		if !(errors.As(err, &ee) && ee.ExitCode() == 3010) { // 3010 — нужна перезагрузка, это успех
			logMSIProblems(c, msiLog)
			return "", fmt.Errorf("установка не завершилась (%v). Если отказался от запроса администратора — нажми кнопку ещё раз и подтверди. Не помогло — перезагрузи компьютер и поставь iTunes обычным способом (скачать: %s): вместе с ним встанет и драйвер", err, appleITunesDirectURL)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if driverState(ctx) == "ok" {
		return "Драйвер установлен и работает. Переподключи iPhone.", nil
	}
	if startDriverService(true) {
		return "Драйвер установлен и работает. Переподключи iPhone.", nil
	}
	return "Драйвер установлен. Перезагрузи компьютер, если iPhone всё ещё не виден.", nil
}

func (s *Server) installCerts(c *JobCtl) (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("установка сертификатов нужна только на Windows")
	}
	var certExe string
	for _, cand := range []string{filepath.Join(s.files, "UpdRootsCert.exe"), filepath.Join(s.base, "UpdRootsCert.exe")} {
		if fileExists(cand) {
			certExe = cand
			break
		}
	}
	if certExe == "" {
		return "", errors.New("файл UpdRootsCert.exe не найден в папке Files рядом с программой")
	}
	c.Progress(-1, "Устанавливаю корневые сертификаты… Подтверди запрос Windows, если он появится")
	cmd := exec.Command(certExe, "/VERYSILENT", "/Tasks=RootCert,RussCert")
	hideWindow(cmd)
	err := cmd.Run()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "elevation") {
		ps := fmt.Sprintf(`Start-Process -FilePath '%s' -ArgumentList '/VERYSILENT','/Tasks=RootCert,RussCert' -Verb RunAs -Wait`, strings.ReplaceAll(certExe, "'", "''"))
		elev := exec.Command("powershell", "-NoProfile", "-Command", ps)
		hideWindow(elev)
		err = elev.Run()
	}
	if err != nil {
		return "", fmt.Errorf("установка сертификатов не завершилась (%v)", err)
	}
	return "Корневые сертификаты установлены.", nil
}

func certsInstalled(ctx context.Context) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	cmd := exec.CommandContext(ctx, "certutil", "-store", "Root", "Russian Trusted Root CA")
	hideWindow(cmd)
	return cmd.Run() == nil
}

func (s *Server) certsCheck(ctx context.Context) Check {
	g := "Драйвер iPhone"
	if certsInstalled(ctx) {
		return Check{Group: g, Name: "Корневые сертификаты (Минцифры)", OK: true, Info: "Установлены в системе"}
	}
	return Check{
		Group:  g,
		Name:   "Корневые сертификаты (Минцифры)",
		Info:   "Не найдены",
		Hint:   "Установи корневые сертификаты (UpdRootsCert) для корректной работы защищённых соединений.",
		Action: "install-certs",
	}
}

func saveBody(resp *http.Response, dst string, c *JobCtl) error {
	defer resp.Body.Close()
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	var done int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if total > 0 {
				c.Progress(float64(done)/float64(total)*100, fmt.Sprintf("Скачиваю драйвер с сайта Apple: %s из %s", mb(done), mb(total)))
			} else {
				c.Progress(-1, "Скачиваю драйвер с сайта Apple: "+mb(done))
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// logMSIProblems кладёт в журнал (а значит, и в отчёт автору) строки подробного журнала установщика с настоящей причиной сбоя.
func logMSIProblems(c *JobCtl, path string) {
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := string(b)
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE { // журнал msiexec — UTF-16
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		text = string(utf16.Decode(u))
	}
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		l := strings.ToLower(ln)
		if strings.Contains(l, "return value 3") || strings.Contains(l, "error ") || strings.Contains(l, "ошибка") || strings.Contains(l, "failed") {
			out = append(out, strings.TrimSpace(ln))
		}
	}
	if len(out) > 12 {
		out = out[len(out)-12:]
	}
	for _, ln := range out {
		if len(ln) > 300 {
			ln = ln[:300]
		}
		c.Log("установщик: " + ln)
	}
}
