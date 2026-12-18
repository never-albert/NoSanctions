package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAuth(t *testing.T, tag string) {
	t.Helper()
	_ = os.MkdirAll(ipatoolHome(), 0o700)
	for _, f := range authFiles {
		if err := os.WriteFile(filepath.Join(ipatoolHome(), f), []byte(tag+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParkAndUnpark(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	writeAuth(t, "ru-")
	if err := parkAccount(Account{LoggedIn: true, Email: "Ru@Mail.com", Name: "Рус", Storefront: "RU"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ipatoolHome(), "login")); err == nil {
		t.Fatal("после parkAccount активный вход должен исчезнуть")
	}
	list := SavedAccounts()
	if len(list) != 1 || list[0].Email != "Ru@Mail.com" || list[0].Name != "Рус" || list[0].Storefront != "RU" {
		t.Fatalf("список: %+v", list)
	}
	// второй аккаунт на месте активного, потом меняем местами
	writeAuth(t, "us-")
	if err := parkAccount(Account{LoggedIn: true, Email: "us@icloud.com", Storefront: "US"}); err != nil {
		t.Fatal(err)
	}
	if n := len(SavedAccounts()); n != 2 {
		t.Fatalf("ждали 2 аккаунта, есть %d", n)
	}
	if err := unparkAccount("ru@mail.com"); err != nil { // регистр не важен
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(ipatoolHome(), "cookies"))
	if string(b) != "ru-cookies" {
		t.Fatalf("вернулся не тот вход: %q", b)
	}
	if n := len(SavedAccounts()); n != 1 {
		t.Fatalf("после возврата в запасе должен остаться 1, есть %d", n)
	}
}

func TestForgetAndUnsafeNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	writeAuth(t, "x-")
	if err := parkAccount(Account{LoggedIn: true, Email: "../../evil@x.com"}); err != nil {
		t.Fatal(err)
	}
	if d := safeAccountDirName("../../evil@x.com"); d != "_.._evil@x.com" && filepath.Base(d) != d {
		t.Fatalf("небезопасное имя папки: %q", d)
	}
	if err := ForgetAccount("nobody@x.com"); err == nil {
		t.Fatal("чужого аккаунта в списке нет — должна быть ошибка")
	}
	if err := ForgetAccount("../../evil@x.com"); err != nil {
		t.Fatal(err)
	}
	if n := len(SavedAccounts()); n != 0 {
		t.Fatalf("после «убрать» список должен быть пуст, есть %d", n)
	}
}

func TestSortPurchasesNewestFirst(t *testing.T) {
	d := func(s string) time.Time { tm, _ := parseAnyDate(s); return tm }
	for _, tc := range [][]string{
		{"21 Sep 2026", "2 Oct 2026", "3 Dec 2026"}, // ipatool отдал старые первыми
		{"3 Dec 2026", "2 Oct 2026", "21 Sep 2026"}, // или свежие первыми
		{"Sep 21, 2026", "Oct 2, 2026", "Dec 3, 2026"},
	} {
		var apps []StoreApp
		var times []time.Time
		var oks []bool
		for _, s := range tc {
			tm, ok := parseAnyDate(s)
			if !ok {
				t.Fatalf("дата не разобралась: %q", s)
			}
			apps = append(apps, StoreApp{Date: s})
			times, oks = append(times, tm), append(oks, ok)
		}
		got := sortPurchasesNewestFirst(apps, times, oks)
		if !d(got[0].Date).After(d(got[1].Date)) || !d(got[1].Date).After(d(got[2].Date)) {
			t.Fatalf("порядок неверный для %v: %v", tc, got)
		}
	}
	if shortDate("Sep 21, 2026") != "21.09.2026" {
		t.Fatalf("shortDate: %q", shortDate("Sep 21, 2026"))
	}
}

func TestSortSavedPurchases(t *testing.T) {
	in := []byte(`{"mode":"90","saved":5,"apps":[{"id":"1","date":"Sep 21, 2026"},{"id":"3","date":"Dec 10, 2026"},{"id":"2","date":"Oct 02, 2026"}]}`)
	var out struct {
		Mode string `json:"mode"`
		Apps []struct {
			ID string `json:"id"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(sortSavedPurchases(in), &out); err != nil {
		t.Fatal(err)
	}
	if out.Mode != "90" || len(out.Apps) != 3 || out.Apps[0].ID != "3" || out.Apps[1].ID != "2" || out.Apps[2].ID != "1" {
		t.Fatalf("плохой порядок: %+v", out)
	}
	bad := []byte(`{"apps":[{"id":"1"},{"id":"2","date":"Sep 21, 2026"}]}`)
	if string(sortSavedPurchases(bad)) != string(bad) {
		t.Fatal("без дат список не трогаем")
	}
}
