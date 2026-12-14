package main

import (
	"context"
	"testing"
	"time"
)

func waitDone(t *testing.T, b *loginBG, id int64) LoginStatus {
	for i := 0; i < 200; i++ {
		st := b.status(id)
		if !st.Running {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("вход не завершился")
	return LoginStatus{}
}

func TestLoginBGFinishes(t *testing.T) {
	var b loginBG
	id := b.start("a@b.c", func(ctx context.Context) LoginResult {
		time.Sleep(30 * time.Millisecond)
		return LoginResult{OK: true}
	})
	if st := b.status(id); !st.Running || st.Result != nil {
		t.Fatalf("сразу после старта вход должен идти: %+v", st)
	}
	st := waitDone(t, &b, id)
	if st.Result == nil || !st.Result.OK {
		t.Fatalf("%+v", st)
	}
	if st := b.status(id + 1); !st.Gone {
		t.Fatal("чужой номер должен быть «нет такого»")
	}
}

func TestLoginBGCancel(t *testing.T) {
	var b loginBG
	id := b.start("a@b.c", func(ctx context.Context) LoginResult {
		<-ctx.Done()
		return LoginResult{OK: true} // отменённый вход не должен «выиграть»
	})
	if !b.cancelCurrent() {
		t.Fatal("отмена не сработала")
	}
	st := waitDone(t, &b, id)
	if st.Result == nil || st.Result.OK || st.Result.Error != "cancelled" {
		t.Fatalf("%+v", st)
	}
}

func TestLoginBGNewReplacesOld(t *testing.T) {
	var b loginBG
	first := b.start("a@b.c", func(ctx context.Context) LoginResult { <-ctx.Done(); return LoginResult{Error: "old"} })
	second := b.start("a@b.c", func(ctx context.Context) LoginResult { return LoginResult{NeedCode: true} })
	if st := b.status(first); !st.Gone {
		t.Fatal("старый вход должен быть заменён")
	}
	if st := waitDone(t, &b, second); st.Result == nil || !st.Result.NeedCode {
		t.Fatalf("%+v", st)
	}
}
