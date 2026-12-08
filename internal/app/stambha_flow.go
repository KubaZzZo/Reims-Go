package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/i18n"
	"github.com/Nwflower/reims-go/internal/plugin"
)

func (a *App) currentInstallLocale() i18n.Locale {
	a.mu.Lock()
	var loc i18n.Locale
	if a.cfg != nil {
		loc = a.cfg.Locale
	}
	a.mu.Unlock()
	return i18n.EffectiveLocale(loc)
}

func localizedInstallSummary(loc i18n.Locale, text plugin.LocalizedText) string {
	if loc == i18n.ZhCN && strings.TrimSpace(text.ZhCN) != "" {
		return strings.TrimSpace(text.ZhCN)
	}
	if strings.TrimSpace(text.EnUS) != "" {
		return strings.TrimSpace(text.EnUS)
	}
	return strings.TrimSpace(text.ZhCN)
}

func formatInstallSupervisorLogLine(p driver.InstallProgress, summary string) string {
	text := strings.TrimSpace(summary)
	if text == "" {
		text = strings.TrimSpace(p.Stage)
	}
	if step := strings.TrimSpace(p.Step); step != "" && !strings.Contains(text, step) {
		if text != "" {
			text = text + " (" + step + ")"
		} else {
			text = step
		}
	}
	if text == "" {
		return ""
	}
	if p.Percent >= 0 && p.Percent <= 100 {
		return fmt.Sprintf("Install [%d%%]: %s", p.Percent, text)
	}
	return "Install: " + text
}

// installSupervisedElsewhereFor is how long the poller leaves a VM to the
// process that already follows its installation before it looks again.
const installSupervisedElsewhereFor = 5 * time.Minute

var installSupervisorNow = time.Now

func (a *App) cancelInstallSupervisor(key string) {
	a.mu.Lock()
	if entry, ok := a.installSupervisors[key]; ok {
		entry.cancel()
		delete(a.installSupervisors, key)
	}
	delete(a.installSupervisedElsewhere, key)
	a.mu.Unlock()
}

func (a *App) ensureInstallSupervisor(vm driver.VMInfo) {
	ref := vm.Ref()
	if ref.Name == "" {
		return
	}
	vm.DriverID = ref.DriverID
	sup, ok := a.driverFor(vm).(driver.InstallSupervisor)
	if !ok || sup == nil {
		return
	}
	key := ref.Key()

	a.mu.Lock()
	_, exists := a.installSupervisors[key]
	elsewhereAt, elsewhere := a.installSupervisedElsewhere[key]
	a.mu.Unlock()
	if exists || (elsewhere && installSupervisorNow().Sub(elsewhereAt) < installSupervisedElsewhereFor) {
		return
	}

	needed, err := sup.NeedsContinuation(ref.Name)
	if err != nil || !needed {
		return
	}

	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	supCtx, cancel := context.WithCancel(baseCtx)

	a.mu.Lock()
	_, exists = a.installSupervisors[key]
	elsewhereAt, elsewhere = a.installSupervisedElsewhere[key]
	if exists || (elsewhere && installSupervisorNow().Sub(elsewhereAt) < installSupervisedElsewhereFor) {
		a.mu.Unlock()
		cancel()
		return
	}
	if a.installSupervisors == nil {
		a.installSupervisors = make(map[string]rebootWatcherEntry)
	}
	if a.installSupervisedElsewhere == nil {
		a.installSupervisedElsewhere = make(map[string]time.Time)
	}
	delete(a.installSupervisedElsewhere, key)
	a.nextWatcherID++
	myID := a.nextWatcherID
	a.installSupervisors[key] = rebootWatcherEntry{id: myID, cancel: cancel}
	a.mu.Unlock()

	go func() {
		removeEntry := func() {
			cancel()
			a.mu.Lock()
			if cur, ok := a.installSupervisors[key]; ok && cur.id == myID {
				delete(a.installSupervisors, key)
			}
			a.mu.Unlock()
		}
		defer removeEntry()

		var (
			havePrev    bool
			lastStep    string
			lastPercent int
			lastSummary string
			seenLines   = make(map[string]bool)
		)

		opts := driver.SuperviseOptions{
			StartNext: func(context.Context) error {
				return a.StartVM(ref.DriverID, ref.Name)
			},
			OnUpdate: func(u driver.InstallUpdate) {
				summary := localizedInstallSummary(a.currentInstallLocale(), u.Progress.Summary)
				if !havePrev || u.Progress.Step != lastStep || u.Progress.Percent != lastPercent || summary != lastSummary {
					havePrev = true
					lastStep = u.Progress.Step
					lastPercent = u.Progress.Percent
					lastSummary = summary
					if line := formatInstallSupervisorLogLine(u.Progress, summary); line != "" && !seenLines[line] {
						seenLines[line] = true
						a.emitVMLogForDriver(ref.DriverID, ref.Name, line)
					}
				}
				a.wakePoll()
				a.emitStateChanged()
			},
		}

		err := sup.SuperviseInstall(supCtx, ref.Name, opts)
		switch {
		case err == nil:
			removeEntry()
			a.wakePoll()
			a.emitStateChanged()
		case errors.Is(err, driver.ErrAlreadySupervised):
			a.mu.Lock()
			if a.installSupervisedElsewhere == nil {
				a.installSupervisedElsewhere = make(map[string]time.Time)
			}
			a.installSupervisedElsewhere[key] = installSupervisorNow()
			a.mu.Unlock()
			a.emitVMLogForDriver(ref.DriverID, ref.Name, "Install supervisor already running in another process for "+ref.Name)
			removeEntry()
		case supCtx.Err() != nil && errors.Is(err, supCtx.Err()):
			removeEntry()
		default:
			a.emitVMLogForDriver(ref.DriverID, ref.Name, "Install error: "+err.Error())
			removeEntry()
			a.wakePoll()
			a.emitStateChanged()
		}
	}()
}
