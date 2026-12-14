package main

// Отчёт одной кнопкой: программа шлёт отчёт (пароль вырезан, почта скрыта) посреднику автора, а тот кладёт его
// в закрытую группу. Ключа бота в программе и в репозитории нет — он живёт только у посредника (папка relay).
// Автор отвечает (Reply) на сообщение с отчётом — посредник запоминает ответ, а программа раз в пару минут
// спрашивает, нет ли ответа на её отчёты, и показывает его в окне «Ответ автора».
// Адрес посредника лежит в links.json — его можно сменить без новой версии.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ReportRelay string // адрес посредника: https://….workers.dev

	reRelayURL = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:\d+)?$`)

	reportMu   sync.Mutex
	reportLast time.Time

	replyKeep = 60 * 24 * time.Hour // сколько ждём ответ на отчёт
)

// setReportRelay принимает только адрес вида https://хост — без путей и параметров.
func setReportRelay(u string) {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if reRelayURL.MatchString(u) {
		ReportRelay = u
	}
}

func reportCanSend() bool { return ReportRelay != "" }

// ---------- хранилище отправленных отчётов и ответов ----------

type sentReport struct {
	No     string    `json:"no"`
	Secret string    `json:"secret"` // знает только эта программа и посредник (хранит лишь отпечаток)
	At     time.Time `json:"at"`
	Last   int64     `json:"last"` // номер последнего полученного ответа
}

type authorReply struct {
	No   string    `json:"no"`
	ID   int64     `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	Read bool      `json:"read"`
}

type replyStore struct {
	mu      sync.Mutex
	path    string        // пусто — без записи на диск (тесты)
	Sent    []sentReport  `json:"sent"`
	Replies []authorReply `json:"replies"`
}

var reports = &replyStore{}

func loadReplyStore(path string) *replyStore {
	st := &replyStore{path: path}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, st)
	}
	st.prune()
	return st
}

func (st *replyStore) prune() {
	cut := time.Now().Add(-replyKeep)
	var sent []sentReport
	for _, r := range st.Sent {
		if r.At.After(cut) {
			sent = append(sent, r)
		}
	}
	st.Sent = sent
	var rep []authorReply
	for _, r := range st.Replies {
		if r.At.After(cut) {
			rep = append(rep, r)
		}
	}
	st.Replies = rep
}

func (st *replyStore) saveLocked() {
	if st.path == "" {
		return
	}
	b, _ := json.MarshalIndent(st, "", " ")
	tmp := st.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, st.path)
	}
}

func (st *replyStore) addSent(no, secret string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.Sent = append(st.Sent, sentReport{No: no, Secret: secret, At: time.Now()})
	st.prune()
	st.saveLocked()
}

func (st *replyStore) waiting() []sentReport {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.prune()
	return append([]sentReport(nil), st.Sent...)
}

// add складывает полученные ответы (повторы по номеру ответа отбрасываются). Возвращает, сколько новых.
func (st *replyStore) add(in []authorReply) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := 0
	for _, r := range in {
		dup := false
		for _, e := range st.Replies {
			if e.No == r.No && e.ID == r.ID {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		r.At = time.Now()
		st.Replies = append(st.Replies, r)
		n++
		for i := range st.Sent {
			if st.Sent[i].No == r.No && st.Sent[i].Last < r.ID {
				st.Sent[i].Last = r.ID
			}
		}
	}
	if n > 0 {
		sort.SliceStable(st.Replies, func(i, j int) bool { return st.Replies[i].ID < st.Replies[j].ID })
		st.saveLocked()
	}
	return n
}

func (st *replyStore) unread() []authorReply {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []authorReply
	for _, r := range st.Replies {
		if !r.Read {
			out = append(out, r)
		}
	}
	return out
}

// recent — последние n ответов (старые первыми): чтобы прочитанный ответ можно было открыть снова.
func (st *replyStore) recent(n int) []authorReply {
	st.mu.Lock()
	defer st.mu.Unlock()
	r := st.Replies
	if len(r) > n {
		r = r[len(r)-n:]
	}
	return append([]authorReply(nil), r...)
}

func (st *replyStore) markRead() {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.Replies {
		st.Replies[i].Read = true
	}
	st.saveLocked()
}

// ---------- отправка и получение ----------

func newReportSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// relayError — понятный человеку текст; технические подробности только в журнале.
func relayDo(ctx context.Context, req *http.Request) (int, []byte, error) {
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, nil
}

// sendReport отправляет файл отчёта посреднику. Возвращает номер отчёта.
func sendReport(ctx context.Context, path string) (string, error) {
	if !reportCanSend() {
		return "", errors.New("отправка отчётов пока не настроена")
	}
	reportMu.Lock()
	if time.Since(reportLast) < 20*time.Second {
		reportMu.Unlock()
		return "", errors.New("отчёт только что отправлен — подожди полминуты")
	}
	reportLast = time.Now()
	reportMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	data = shrinkReport(data)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(data)
	_ = zw.Close()
	secret := newReportSecret()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("secret", secret)
	_ = mw.WriteField("version", AppVersion)
	_ = mw.WriteField("os", osName())
	_ = mw.WriteField("gz", "1")
	fw, _ := mw.CreateFormFile("file", "report.txt.gz")
	_, _ = fw.Write(gz.Bytes())
	_ = mw.Close()

	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequest("POST", ReportRelay+"/report", &body)
	if err != nil {
		return "", errors.New("не получилось отправить отчёт")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	code, raw, err := relayDo(ctx, req)
	if err != nil {
		logf("отчёт: посредник не отвечает (%s)", err.Error())
		return "", errors.New("не получилось связаться с сервером отчётов")
	}
	var r struct {
		OK    bool   `json:"ok"`
		No    string `json:"no"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &r)
	if code != 200 || !r.OK || !regexp.MustCompile(`^\d{5,8}$`).MatchString(r.No) {
		logf("отчёт: посредник ответил %d (%s)", code, r.Error)
		if reCyrillic.MatchString(r.Error) {
			return "", errors.New(r.Error)
		}
		return "", fmt.Errorf("сервер отчётов не принял отчёт (%d)", code)
	}
	reports.addSent(r.No, secret)
	logf("отчёт №%s отправлен Диме", r.No)
	return r.No, nil
}

// shrinkReport оставляет начало (версия, проверка системы) и конец журнала: так отчёт после сжатия
// остаётся маленьким и проходит даже там, где провайдеры режут соединение после 16 КБ.
func shrinkReport(b []byte) []byte {
	const head, tail = 20000, 100000
	if len(b) <= head+tail {
		return b
	}
	out := append([]byte(nil), b[:head]...)
	out = append(out, []byte("\n\n… середина журнала вырезана, чтобы отчёт был маленьким; полный журнал остался у человека …\n\n")...)
	return append(out, b[len(b)-tail:]...)
}

// pollReplies спрашивает у посредника, нет ли ответов автора на наши отчёты.
func pollReplies(ctx context.Context) int {
	if !reportCanSend() {
		return 0
	}
	waiting := reports.waiting()
	if len(waiting) == 0 {
		return 0
	}
	if len(waiting) > 30 {
		waiting = waiting[len(waiting)-30:]
	}
	type item struct {
		No     string `json:"no"`
		Secret string `json:"secret"`
		After  int64  `json:"after"`
	}
	var items []item
	for _, w := range waiting {
		items = append(items, item{w.No, w.Secret, w.Last})
	}
	b, _ := json.Marshal(map[string]interface{}{"items": items})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequest("POST", ReportRelay+"/replies", bytes.NewReader(b))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	code, raw, err := relayDo(ctx, req)
	if err != nil || code != 200 {
		return 0 // тихо: свет, сети или посредника нет — спросим в следующий раз
	}
	var r struct {
		OK      bool `json:"ok"`
		Replies []struct {
			No   string `json:"no"`
			ID   int64  `json:"id"`
			Text string `json:"text"`
		} `json:"replies"`
	}
	if json.Unmarshal(raw, &r) != nil || !r.OK {
		return 0
	}
	var in []authorReply
	for _, x := range r.Replies {
		if strings.TrimSpace(x.Text) != "" {
			in = append(in, authorReply{No: x.No, ID: x.ID, Text: x.Text})
		}
	}
	n := reports.add(in)
	if n > 0 {
		logf("получен ответ Димы на отчёт (%d)", n)
	}
	return n
}

// watchReplies раз в пару минут проверяет ответы, пока программа открыта.
func watchReplies(ctx context.Context) {
	select {
	case <-time.After(15 * time.Second):
	case <-ctx.Done():
		return
	}
	for {
		pollReplies(ctx)
		select {
		case <-time.After(2 * time.Minute):
		case <-ctx.Done():
			return
		}
	}
}
