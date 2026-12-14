package main

// Вход в фоне.
//
// Раньше /api/login был одним долгим запросом: окно ждало ответа до двух минут. У части людей
// (антивирусы, которые проверяют трафик) такой запрос обрывался ровно через 15 секунд.
// Теперь вход запускается и сразу отвечает «начал», а окно каждую секунду спрашивает, как дела.

import (
	"context"
	"sync"
	"time"
)

type loginJob struct {
	id     int64
	email  string
	start  time.Time
	cancel context.CancelFunc
	done   bool
	res    LoginResult
}

// loginBG держит один текущий вход. Новый вход отменяет предыдущий.
type loginBG struct {
	mu  sync.Mutex
	seq int64
	cur *loginJob
}

// LoginStatus — то, что видит окно.
type LoginStatus struct {
	ID      int64        `json:"id"`
	Running bool         `json:"running"`
	Elapsed int          `json:"elapsed"` // секунд с начала входа
	Gone    bool         `json:"gone,omitempty"`
	Result  *LoginResult `json:"result,omitempty"`
}

// start запускает run в фоне и сразу возвращает номер входа.
func (b *loginBG) start(email string, run func(ctx context.Context) LoginResult) int64 {
	b.mu.Lock()
	if b.cur != nil && !b.cur.done {
		b.cur.cancel()
	}
	b.seq++
	ctx, cancel := context.WithCancel(context.Background())
	j := &loginJob{id: b.seq, email: email, start: time.Now(), cancel: cancel}
	b.cur = j
	b.mu.Unlock()
	go func() {
		res := run(ctx)
		b.mu.Lock()
		if !j.done { // не отменён: иначе результат уже записан «Отменено»
			j.done, j.res = true, res
		}
		b.mu.Unlock()
		if res.NeedCode { // вход остаётся открытым и ждёт код — его закроет следующий вход или отмена
			return
		}
		cancel()
	}()
	return j.id
}

func (b *loginBG) status(id int64) LoginStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	j := b.cur
	if j == nil || j.id != id {
		return LoginStatus{ID: id, Gone: true}
	}
	st := LoginStatus{ID: id, Running: !j.done, Elapsed: int(time.Since(j.start).Seconds())}
	if j.done {
		r := j.res
		st.Result = &r
	}
	return st
}

// cancelCurrent отменяет идущий вход. Возвращает true, если что-то отменили.
func (b *loginBG) cancelCurrent() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cur == nil || b.cur.done {
		return false
	}
	b.cur.done = true
	b.cur.res = LoginResult{Error: "cancelled", Hint: "Вход отменён."}
	b.cur.cancel()
	return true
}
