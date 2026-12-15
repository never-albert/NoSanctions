package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type AutoPurchaseState struct {
	Running        bool     `json:"running"`
	Enabled        bool     `json:"enabled"`
	LastRun        int64    `json:"lastRun"`
	NextRun        int64    `json:"nextRun"`
	LastError      string   `json:"lastError,omitempty"`
	PurchasedCount int      `json:"purchasedCount"`
	CheckedCount   int      `json:"checkedCount"`
	DoneCount      int      `json:"doneCount"`
	Log            []string `json:"log"`
}

type autoPurchaser struct {
	mu      sync.Mutex
	state   AutoPurchaseState
	doneIDs map[string]bool
	path    string
	wake    chan struct{}
}

func newAutoPurchaser(cfgDir string) *autoPurchaser {
	ap := &autoPurchaser{
		doneIDs: map[string]bool{},
		path:    filepath.Join(cfgDir, "autopurchase_done.json"),
		wake:    make(chan struct{}, 1),
	}
	if data, err := os.ReadFile(ap.path); err == nil {
		var ids []string
		if json.Unmarshal(data, &ids) == nil {
			for _, id := range ids {
				ap.doneIDs[id] = true
			}
		}
	}
	ap.state.DoneCount = len(ap.doneIDs)
	ap.state.Log = []string{}
	return ap
}

func (ap *autoPurchaser) saveDoneLocked() {
	ids := make([]string, 0, len(ap.doneIDs))
	for id := range ap.doneIDs {
		ids = append(ids, id)
	}
	data, _ := json.Marshal(ids)
	_ = os.WriteFile(ap.path, data, 0o600)
	ap.state.DoneCount = len(ap.doneIDs)
}

func (ap *autoPurchaser) addLog(msg string) {
	line := time.Now().Format("15:04:05") + " " + msg
	ap.mu.Lock()
	ap.state.Log = append(ap.state.Log, line)
	if len(ap.state.Log) > 60 {
		ap.state.Log = ap.state.Log[len(ap.state.Log)-60:]
	}
	ap.mu.Unlock()
	logf("авто-покупка: " + msg)
}

func (ap *autoPurchaser) Trigger() {
	select {
	case ap.wake <- struct{}{}:
	default:
	}
}

func (s *Server) normalizeAutoPurchase(cfg AutoPurchaseConfig) AutoPurchaseConfig {
	if cfg.IntervalMinutes <= 0 {
		cfg.IntervalMinutes = 60
		cfg.OnlyMasked = true
		if len(cfg.Categories) == 0 {
			cfg.AllCategories = true
		}
	}
	return cfg
}

func (s *Server) runAutoPurchaseLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		cfg := s.normalizeAutoPurchase(s.settings.Get().AutoPurchase)
		s.ap.mu.Lock()
		s.ap.state.Enabled = cfg.Enabled
		next := s.ap.state.NextRun
		if cfg.Enabled && next == 0 {
			next = time.Now().Unix()
			s.ap.state.NextRun = next
		}
		if !cfg.Enabled {
			s.ap.state.NextRun = 0
		}
		s.ap.mu.Unlock()

		if cfg.Enabled && time.Now().Unix() >= next {
			s.runAutoPurchaseOnce(ctx, cfg)
		}

		select {
		case <-ctx.Done():
			return
		case <-apWake(s.ap):
			cfg = s.normalizeAutoPurchase(s.settings.Get().AutoPurchase)
			if cfg.Enabled {
				s.runAutoPurchaseOnce(ctx, cfg)
			}
		case <-t.C:
		}
	}
}

func apWake(ap *autoPurchaser) <-chan struct{} {
	if ap == nil {
		return nil
	}
	return ap.wake
}

func (s *Server) runAutoPurchaseOnce(ctx context.Context, cfg AutoPurchaseConfig) {
	s.ap.mu.Lock()
	if s.ap.state.Running {
		s.ap.mu.Unlock()
		return
	}
	s.ap.state.Running = true
	s.ap.state.LastError = ""
	s.ap.state.Enabled = cfg.Enabled
	s.ap.mu.Unlock()

	defer func() {
		s.ap.mu.Lock()
		s.ap.state.Running = false
		s.ap.state.LastRun = time.Now().Unix()
		if s.settings.Get().AutoPurchase.Enabled {
			iv := s.normalizeAutoPurchase(s.settings.Get().AutoPurchase).IntervalMinutes
			s.ap.state.NextRun = time.Now().Add(time.Duration(iv) * time.Minute).Unix()
		} else {
			s.ap.state.NextRun = 0
		}
		s.ap.mu.Unlock()
	}()

	if s.toolErr != "" {
		s.ap.mu.Lock()
		s.ap.state.LastError = s.toolErr
		s.ap.mu.Unlock()
		return
	}

	authCtx, cancelAuth := context.WithTimeout(ctx, 20*time.Second)
	s.authMu.RLock()
	acc := s.tools.AuthInfo(authCtx)
	s.authMu.RUnlock()
	cancelAuth()
	if !acc.LoggedIn {
		s.ap.mu.Lock()
		s.ap.state.LastError = "Войди в Apple ID, чтобы работала авто-покупка"
		s.ap.mu.Unlock()
		s.ap.addLog("Пропуск: нет активного входа в Apple ID")
		return
	}

	loadCtx, cancelLoad := context.WithTimeout(ctx, 25*time.Second)
	s.catalog.Load(loadCtx, s)
	cancelLoad()

	catSet := map[string]bool{}
	for _, c := range cfg.Categories {
		catSet[c] = true
	}
	if !cfg.AllCategories && len(catSet) == 0 {
		s.ap.addLog("Пропуск: не выбрано ни одной категории")
		return
	}

	entries := s.catalog.Entries()
	var targets []Entry
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		if cfg.OnlyMasked && e.Store == "" {
			continue
		}
		if !cfg.AllCategories && !catSet[e.Category] {
			continue
		}
		s.ap.mu.Lock()
		already := s.ap.doneIDs[e.ID]
		s.ap.mu.Unlock()
		if already {
			continue
		}
		infoCache.Lock()
		inf, ok := infoCache.m[e.ID]
		infoCache.Unlock()
		if ok && inf.Checked && !inf.InStore {
			continue
		}
		targets = append(targets, e)
	}

	if len(targets) == 0 {
		s.ap.addLog("Новых доступных приложений для привязки нет")
		return
	}

	s.ap.addLog(fmt.Sprintf("Проверяю %d новых приложений…", len(targets)))
	for _, e := range targets {
		if ctx.Err() != nil || !s.settings.Get().AutoPurchase.Enabled {
			return
		}
		pCtx, cancelP := context.WithTimeout(ctx, 45*time.Second)
		err := s.tools.Purchase(pCtx, e.ID)
		cancelP()

		label := e.Name
		if e.Store != "" && e.Brand != "" {
			label = fmt.Sprintf("%s → маскировка «%s»", e.Brand, e.Store)
		}
		s.ap.mu.Lock()
		s.ap.state.CheckedCount++
		if err == nil {
			s.ap.doneIDs[e.ID] = true
			s.ap.state.PurchasedCount++
			s.ap.saveDoneLocked()
			s.ap.mu.Unlock()
			s.ap.addLog(fmt.Sprintf("✓ Привязано к Apple ID: %s (%s)", label, e.ID))
		} else {
			low := strings.ToLower(err.Error())
			if strings.Contains(low, "login") || strings.Contains(low, "auth") || strings.Contains(low, "password") || strings.Contains(low, "2fa") {
				s.ap.state.LastError = "Сессия Apple ID истекла — войди заново"
				s.ap.mu.Unlock()
				s.ap.addLog("Остановлено: требуется повторный вход в Apple ID")
				return
			}
			// Платное, уже куплено или недоступно в регионе — запоминаем, чтобы не дёргать каждый час
			s.ap.doneIDs[e.ID] = true
			s.ap.saveDoneLocked()
			s.ap.mu.Unlock()
			if strings.Contains(low, "license already exists") || strings.Contains(low, "already purchased") {
				s.ap.addLog(fmt.Sprintf("✓ Уже есть в Apple ID: %s (%s)", label, e.ID))
			} else {
				s.ap.addLog(fmt.Sprintf("— Пропущено: %s (%s)", label, err.Error()))
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Server) handleAutoPurchase(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var req struct {
			Enabled         *bool    `json:"enabled"`
			AllCategories   *bool    `json:"allCategories"`
			OnlyMasked      *bool    `json:"onlyMasked"`
			Categories      []string `json:"categories"`
			IntervalMinutes *int     `json:"intervalMinutes"`
			RunNow          bool     `json:"runNow"`
		}
		if err := readBody(r, &req); err != nil {
			writeErr(w, 400, "плохой запрос")
			return
		}
		updated := s.settings.Update(func(x *Settings) {
			if req.Enabled != nil {
				x.AutoPurchase.Enabled = *req.Enabled
			}
			if req.AllCategories != nil {
				x.AutoPurchase.AllCategories = *req.AllCategories
			}
			if req.OnlyMasked != nil {
				x.AutoPurchase.OnlyMasked = *req.OnlyMasked
			}
			if req.Categories != nil {
				x.AutoPurchase.Categories = req.Categories
			}
			if req.IntervalMinutes != nil {
				x.AutoPurchase.IntervalMinutes = *req.IntervalMinutes
			}
			x.AutoPurchase = s.normalizeAutoPurchase(x.AutoPurchase)
		})
		s.ap.mu.Lock()
		s.ap.state.Enabled = updated.AutoPurchase.Enabled
		if updated.AutoPurchase.Enabled {
			if req.RunNow || s.ap.state.NextRun == 0 {
				s.ap.state.NextRun = time.Now().Unix()
			}
		} else {
			s.ap.state.NextRun = 0
		}
		s.ap.mu.Unlock()
		if req.RunNow && updated.AutoPurchase.Enabled {
			s.ap.Trigger()
		}
	}

	cfg := s.normalizeAutoPurchase(s.settings.Get().AutoPurchase)
	s.ap.mu.Lock()
	st := s.ap.state
	st.Enabled = cfg.Enabled
	st.Log = append([]string(nil), s.ap.state.Log...)
	s.ap.mu.Unlock()
	writeJSON(w, map[string]interface{}{"config": cfg, "state": st})
}
