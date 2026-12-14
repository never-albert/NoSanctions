package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Притворяется посредником: принимает отчёт и отдаёт заготовленные ответы.
func fakeRelay(t *testing.T, replies string) (*httptest.Server, *string) {
	var gotSecret string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/report":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			gotSecret = r.FormValue("secret")
			f, _, _ := r.FormFile("file")
			zr, err := gzip.NewReader(f)
			if err != nil || r.FormValue("gz") != "1" {
				t.Errorf("отчёт не сжат: %v", err)
				return
			}
			b, _ := io.ReadAll(zr)
			if string(b) != "журнал отчёта" || r.FormValue("version") != AppVersion {
				t.Errorf("в запросе не то: %q %q", b, r.FormValue("version"))
			}
			w.Write([]byte(`{"ok":true,"no":"48213"}`))
		case "/replies":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), gotSecret) || !strings.Contains(string(b), `"no":"48213"`) {
				t.Errorf("опрос без номера или ключа: %s", b)
			}
			w.Write([]byte(replies))
		default:
			http.NotFound(w, r)
		}
	}))
	return srv, &gotSecret
}

func withRelay(t *testing.T, url string) {
	old, oldStore := ReportRelay, reports
	ReportRelay = url
	reports = &replyStore{}
	reportLast = time.Time{}
	t.Cleanup(func() { ReportRelay, reports = old, oldStore })
}

func TestSendReportAndGetReply(t *testing.T) {
	srv, secret := fakeRelay(t, `{"ok":true,"replies":[{"no":"48213","id":900,"text":"Выйди и войди заново","ts":1}]}`)
	defer srv.Close()
	withRelay(t, srv.URL)
	f := filepath.Join(t.TempDir(), "r.txt")
	os.WriteFile(f, []byte("журнал отчёта"), 0o644)
	no, err := sendReport(t.Context(), f)
	if err != nil || no != "48213" {
		t.Fatal(no, err)
	}
	if len(*secret) < 32 {
		t.Fatal("ключ отчёта слишком короткий")
	}
	if _, err := sendReport(t.Context(), f); err == nil {
		t.Fatal("второй отчёт подряд должен быть отложен")
	}
	if n := pollReplies(t.Context()); n != 1 {
		t.Fatal("ответ не получен", n)
	}
	u := reports.unread()
	if len(u) != 1 || u[0].No != "48213" || u[0].Text != "Выйди и войди заново" {
		t.Fatal(u)
	}
	if w := reports.waiting(); w[0].Last != 900 {
		t.Fatal("не запомнили, до какого ответа дочитали:", w[0].Last)
	}
	if n := pollReplies(t.Context()); n != 0 {
		t.Fatal("тот же ответ показан дважды")
	}
	reports.markRead()
	if len(reports.unread()) != 0 {
		t.Fatal("после «прочитано» ответ остался")
	}
}

func TestReplyStoreSurvivesRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "reports.json")
	st := loadReplyStore(p)
	st.addSent("11111", "aa")
	st.add([]authorReply{{No: "11111", ID: 5, Text: "привет"}})
	st2 := loadReplyStore(p)
	if len(st2.waiting()) != 1 || len(st2.unread()) != 1 {
		t.Fatal("после перезапуска потеряли отчёт или ответ")
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Error("файл с ключами отчётов открыт для всех")
	}
}

func TestRecentKeepsReadReplies(t *testing.T) {
	st := &replyStore{}
	st.add([]authorReply{{No: "1", ID: 1, Text: "a"}, {No: "1", ID: 2, Text: "b"}})
	st.markRead()
	st.add([]authorReply{{No: "1", ID: 3, Text: "c"}})
	if len(st.unread()) != 1 || st.unread()[0].ID != 3 {
		t.Fatal("непрочитанным должен остаться только новый ответ")
	}
	if r := st.recent(2); len(r) != 2 || r[0].ID != 2 || r[1].ID != 3 {
		t.Fatal("recent вернул не последние:", r)
	}
	if len(st.recent(20)) != 3 {
		t.Fatal("прочитанные ответы потерялись")
	}
}

func TestOldReportsForgotten(t *testing.T) {
	st := &replyStore{Sent: []sentReport{{No: "1", Secret: "a", At: time.Now().Add(-70 * 24 * time.Hour)}, {No: "2", Secret: "b", At: time.Now()}}}
	if w := st.waiting(); len(w) != 1 || w[0].No != "2" {
		t.Fatal(w)
	}
}

func TestSendReportRelayDown(t *testing.T) {
	withRelay(t, "http://127.0.0.1:1")
	f := filepath.Join(t.TempDir(), "r.txt")
	os.WriteFile(f, []byte("x"), 0o644)
	_, err := sendReport(t.Context(), f)
	if err == nil || !reCyrillic.MatchString(err.Error()) {
		t.Fatal("ошибка должна быть по-русски:", err)
	}
	if len(reports.waiting()) != 0 {
		t.Fatal("неотправленный отчёт записан как отправленный")
	}
}

func TestRelayRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "error": "Слишком много отчётов подряд. Попробуй через час."})
	}))
	defer srv.Close()
	withRelay(t, srv.URL)
	f := filepath.Join(t.TempDir(), "r.txt")
	os.WriteFile(f, []byte("x"), 0o644)
	_, err := sendReport(t.Context(), f)
	if err == nil || !strings.Contains(err.Error(), "Попробуй через час") {
		t.Fatal(err)
	}
}

func TestSetReportRelayRejectsJunk(t *testing.T) {
	old := ReportRelay
	defer func() { ReportRelay = old }()
	ReportRelay = ""
	for _, bad := range []string{"http://x.dev", "https://x.dev/path?a=b", "javascript:alert(1)", "https://", "не адрес"} {
		setReportRelay(bad)
		if ReportRelay != "" {
			t.Fatalf("принят %q", bad)
		}
	}
	setReportRelay("https://dima-krohobor.example.workers.dev/")
	if ReportRelay != "https://dima-krohobor.example.workers.dev" {
		t.Fatal(ReportRelay)
	}
}

// links.json из репозитория должен читаться; адрес посредника, если задан, должен быть правильного вида.
func TestRepoLinksJSON(t *testing.T) {
	data, err := os.ReadFile("links.json")
	if err != nil {
		t.Fatal(err)
	}
	var l map[string]string
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	if l["channel"] != "" && !strings.HasPrefix(l["channel"], "https://t.me/") {
		t.Fatal("неправильный формат channel в links.json:", l["channel"])
	}
	if l["chat"] != "" && !strings.HasPrefix(l["chat"], "https://t.me/") {
		t.Fatal("неправильный формат chat в links.json:", l["chat"])
	}
	if l["bot"] != "" || l["reportChat"] != "" {
		t.Fatal("в links.json остался ключ бота или номер закрытой группы — их там быть не должно")
	}
	if l["relay"] != "" && !reRelayURL.MatchString(l["relay"]) {
		t.Fatal("адрес посредника неправильного вида:", l["relay"])
	}
}

func TestShrinkReport(t *testing.T) {
	small := []byte("коротко")
	if string(shrinkReport(small)) != "коротко" {
		t.Fatal("короткий отчёт изменился")
	}
	var big bytes.Buffer
	for i := 0; i < 20000; i++ {
		big.WriteString("строка журнала номер 12345 INF ok\n")
	}
	out := shrinkReport(big.Bytes())
	if len(out) > 121000 || !strings.HasPrefix(string(out), "строка") || !strings.HasSuffix(string(out), "ok\n") || !strings.Contains(string(out), "середина журнала вырезана") {
		t.Fatal("обрезка сработала неверно", len(out))
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(out)
	zw.Close()
	if gz.Len() > 16000 {
		t.Fatalf("после сжатия %d байт — не влезает в 16 КБ", gz.Len())
	}
}
