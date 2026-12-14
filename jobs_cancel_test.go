package main

import (
	"fmt"
	"testing"
	"time"
)

func waitGone(j *Jobs, n int) bool {
	for i := 0; i < 100; i++ {
		if len(j.Snapshot()) == n {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestCancelDownloadRemovesJob(t *testing.T) {
	js := &Jobs{}
	job := js.Start("Загрузка: тест", func(c *JobCtl) (string, error) {
		<-c.job.ctx.Done()
		return "", fmt.Errorf("отменено")
	})
	if !js.Cancel(job.ID) {
		t.Fatal("загрузку не удалось отменить")
	}
	if !waitGone(js, 0) {
		t.Fatal("после отмены задача осталась в списке")
	}
}

func TestCancelAllOnlyDownloads(t *testing.T) {
	js := &Jobs{}
	done := make(chan struct{})
	js.Start("Загрузка: A", func(c *JobCtl) (string, error) { <-c.job.ctx.Done(); return "", fmt.Errorf("x") })
	js.Start("Загрузка: B", func(c *JobCtl) (string, error) { <-c.job.ctx.Done(); return "", fmt.Errorf("x") })
	inst := js.Start("Установка: C → iPhone", func(c *JobCtl) (string, error) { <-done; return "ok", nil })
	if n := js.CancelAll(); n != 2 {
		t.Fatalf("отменено %d, ждали 2", n)
	}
	if js.Cancel(inst.ID) {
		t.Fatal("установку отменять нельзя")
	}
	if !waitGone(js, 1) {
		t.Fatal("ждали, что останется только установка")
	}
	close(done)
}

func TestCancelFinishedJobDoesNothing(t *testing.T) {
	js := &Jobs{}
	job := js.Start("Загрузка: готово", func(c *JobCtl) (string, error) { return "ok", nil })
	time.Sleep(100 * time.Millisecond)
	if js.Cancel(job.ID) {
		t.Fatal("законченную задачу отменить нельзя")
	}
	if len(js.Snapshot()) != 1 {
		t.Fatal("законченная задача должна остаться в истории")
	}
}

func TestCancelBatch(t *testing.T) {
	js := &Jobs{}
	for i := 0; i < 3; i++ {
		j := js.Start(fmt.Sprintf("Загрузка: %d", i), func(c *JobCtl) (string, error) { <-c.job.ctx.Done(); return "", fmt.Errorf("x") })
		js.mu.Lock()
		j.Batch = "batch-1"
		js.mu.Unlock()
	}
	other := js.Start("Загрузка: другая", func(c *JobCtl) (string, error) { <-c.job.ctx.Done(); return "", fmt.Errorf("x") })
	if n := js.CancelBatch("batch-1"); n != 3 {
		t.Fatalf("отменено %d, ждали 3", n)
	}
	if !waitGone(js, 1) {
		t.Fatal("должна остаться только задача не из пачки")
	}
	js.Cancel(other.ID)
}
