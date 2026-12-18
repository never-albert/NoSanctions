package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Несколько Apple ID: как в IPA_Downloader, вход ipatool — это три файла в ~/.ipatool.
// Чтобы переключаться без пароля и кода, файлы неактивного аккаунта лежат в отдельной
// папке внутри ~/.ipatool (имя — почта), а при переключении меняются местами.
var authFiles = []string{"account", "cookies", "login"}

// файлы-подписи в папке сохранённого аккаунта (в списке показываем «Имя · регион»)
const (
	accFileEmail      = "email"
	accFileName       = "name"
	accFileStorefront = "storefront"
)

type SavedAccount struct {
	Email      string `json:"email"`
	Name       string `json:"name"`
	Storefront string `json:"storefront"`
}

func safeAccountDirName(email string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	n := strings.TrimLeft(r.Replace(strings.ToLower(strings.TrimSpace(email))), ".")
	if n == "" {
		n = "_"
	}
	return n
}

func accountDir(email string) string {
	return filepath.Join(ipatoolHome(), safeAccountDirName(email))
}

func readSmall(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SavedAccounts — аккаунты, которые лежат «в запасе» (не активный).
func SavedAccounts() []SavedAccount {
	entries, err := os.ReadDir(ipatoolHome())
	if err != nil {
		return nil
	}
	var res []SavedAccount
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(ipatoolHome(), e.Name())
		email := readSmall(filepath.Join(dir, accFileEmail))
		if email == "" {
			continue
		}
		has := false
		for _, f := range authFiles {
			if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
				has = true
				break
			}
		}
		if !has {
			continue
		}
		res = append(res, SavedAccount{
			Email:      email,
			Name:       readSmall(filepath.Join(dir, accFileName)),
			Storefront: readSmall(filepath.Join(dir, accFileStorefront)),
		})
	}
	sort.Slice(res, func(i, j int) bool { return strings.ToLower(res[i].Email) < strings.ToLower(res[j].Email) })
	return res
}

func findSaved(email string) (SavedAccount, bool) {
	for _, a := range SavedAccounts() {
		if strings.EqualFold(a.Email, strings.TrimSpace(email)) {
			return a, true
		}
	}
	return SavedAccount{}, false
}

func moveAuthFile(from, to string) error {
	_ = os.Remove(to)
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		return err
	}
	return os.Remove(from)
}

// parkAccount убирает вход активного аккаунта в его папку (активного после этого нет).
func parkAccount(acc Account) error {
	if !acc.LoggedIn || strings.TrimSpace(acc.Email) == "" {
		return errors.New("нет аккаунта, который можно убрать")
	}
	dir := accountDir(acc.Email)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, f := range authFiles {
		src := filepath.Join(ipatoolHome(), f)
		if _, err := os.Stat(src); err == nil {
			if err := moveAuthFile(src, filepath.Join(dir, f)); err != nil {
				return err
			}
		}
	}
	_ = os.WriteFile(filepath.Join(dir, accFileEmail), []byte(acc.Email), 0o600)
	if acc.Name != "" {
		_ = os.WriteFile(filepath.Join(dir, accFileName), []byte(acc.Name), 0o600)
	}
	if acc.Storefront != "" {
		_ = os.WriteFile(filepath.Join(dir, accFileStorefront), []byte(acc.Storefront), 0o600)
	}
	return nil
}

// unparkAccount возвращает вход аккаунта из его папки на место и убирает папку.
func unparkAccount(email string) error {
	dir := accountDir(email)
	if _, ok := findSaved(email); !ok {
		return errors.New("такого аккаунта в списке нет")
	}
	for _, f := range authFiles {
		src := filepath.Join(dir, f)
		if _, err := os.Stat(src); err == nil {
			if err := moveAuthFile(src, filepath.Join(ipatoolHome(), f)); err != nil {
				return err
			}
		}
	}
	removeAccountDir(dir)
	return nil
}

func removeAccountDir(dir string) {
	for _, f := range append([]string{accFileEmail, accFileName, accFileStorefront}, authFiles...) {
		_ = os.Remove(filepath.Join(dir, f))
	}
	_ = os.Remove(dir)
}

func clearActiveFiles() {
	for _, f := range authFiles {
		_ = os.Remove(filepath.Join(ipatoolHome(), f))
	}
}

// ParkActive прячет вошедший аккаунт в запас (если он есть). Возвращает его почту.
func (t *Tools) ParkActive(ctx context.Context) (string, error) {
	cur := t.AuthInfo(ctx)
	if !cur.LoggedIn {
		return "", nil
	}
	if err := parkAccount(cur); err != nil {
		return "", err
	}
	return cur.Email, nil
}

// SwitchAccount делает активным сохранённый аккаунт; прежний уходит в запас.
func (t *Tools) SwitchAccount(ctx context.Context, email string) error {
	target, ok := findSaved(email)
	if !ok {
		return errors.New("этого аккаунта нет в списке")
	}
	cur := t.AuthInfo(ctx)
	if cur.LoggedIn && strings.EqualFold(cur.Email, target.Email) {
		return nil
	}
	parked := ""
	if cur.LoggedIn {
		if err := parkAccount(cur); err != nil {
			return err
		}
		parked = cur.Email
	} else {
		clearActiveFiles() // остатки неудачного входа не должны мешать
	}
	if err := unparkAccount(target.Email); err != nil {
		if parked != "" {
			_ = unparkAccount(parked)
		}
		return err
	}
	if acc := t.AuthInfo(ctx); !acc.LoggedIn {
		// вход этого аккаунта устарел — он уже ни к чему, возвращаем прежний
		clearActiveFiles()
		if parked != "" {
			_ = unparkAccount(parked)
		}
		return errors.New("вход в этот аккаунт устарел — войди в него заново, пароль и код понадобятся один раз")
	}
	return nil
}

// ForgetAccount удаляет сохранённый (неактивный) аккаунт.
func ForgetAccount(email string) error {
	a, ok := findSaved(email)
	if !ok {
		return errors.New("этого аккаунта нет в списке")
	}
	removeAccountDir(accountDir(a.Email))
	return nil
}
