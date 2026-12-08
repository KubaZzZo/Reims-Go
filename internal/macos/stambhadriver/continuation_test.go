package stambhadriver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/driver"
	rt "github.com/Nwflower/reims-go/internal/runtime"
)

func TestParseInstallSerialRestoreProgressAndImageGap(t *testing.T) {
	logSample := strings.Join([]string{
		"\x1b[2J\x1b[001;001HBdsDxe: starting Boot0002",
		"HOST MEMORY free=15322M heap=4320M code=1168M window=1152M kept=220M pool=746M guest=9088M gpu=0M",
		"INSTALL STAGE step=format_media elapsed=25 s image=unknown",
		"GUEST| restore-step-user-progress = 23",
	}, "\r\n") + "\r\n"

	prog, err := ParseInstallSerial(strings.NewReader(logSample), true, true, InstallStageRestoring)
	if err != nil {
		t.Fatal(err)
	}
	if prog.GuestMemMiB != 9088 || prog.PhaseKey != "formatting" || prog.Percent != 23 || prog.CompleteMarkerSeen {
		t.Fatalf("unexpected formatting progress: %+v", prog)
	}
	if prog.Summary.ZhCN == "" || prog.Summary.EnUS == "" {
		t.Fatalf("missing localized summary: %+v", prog.Summary)
	}

	// Active image write advances above 24%, and 100% image write before sealing caps below 100%.
	midSample := logSample + strings.Join([]string{
		"GUEST| restore-step-user-progress = 24",
		"INSTALL STAGE step=update_ean elapsed=118 s image=5376/10752 MiB (50%)",
	}, "\r\n") + "\r\n"
	midProg, err := ParseInstallSerial(strings.NewReader(midSample), true, true, InstallStageRestoring)
	if err != nil {
		t.Fatal(err)
	}
	if midProg.ImageDoneMiB != 5376 || midProg.ImageTotalMiB != 10752 || midProg.PhaseKey != "writing_image" {
		t.Fatalf("unexpected image progress: %+v", midProg)
	}
	if midProg.Percent <= 24 || midProg.Percent >= 87 {
		t.Fatalf("expected interpolated image percent in (24,87), got %d", midProg.Percent)
	}

	sealingSample := midSample + strings.Join([]string{
		"INSTALL STAGE step=create_protected_filesystems elapsed=935 s image=10752/10752 MiB (100%)",
		"GUEST| restore-step-user-progress = 100",
		"STEP DETAIL installer: cleanup release | 2845128981 blocks executed, 1594590/s ms=1331 unlogged_like_it=6",
	}, "\r\n") + "\r\n"
	sealProg, err := ParseInstallSerial(strings.NewReader(sealingSample), true, true, InstallStageRestoring)
	if err != nil {
		t.Fatal(err)
	}
	if sealProg.CompleteMarkerSeen || sealProg.Percent != 99 {
		t.Fatalf("percent before completion marker = %d (complete=%v), want 99", sealProg.Percent, sealProg.CompleteMarkerSeen)
	}

	doneSample := sealingSample + developmentRestoreCompleteMarker + "\r\nSTELA RESTART code=0x15\r\n"
	doneProg, err := ParseInstallSerial(strings.NewReader(doneSample), true, true, InstallStageRestoring)
	if err != nil {
		t.Fatal(err)
	}
	if !doneProg.CompleteMarkerSeen || doneProg.Percent != 100 || !doneProg.RestartCode15 || doneProg.FailureReason != "" {
		t.Fatalf("unexpected completed restore progress: %+v", doneProg)
	}
}

func setupSupervisedVMFixture(t *testing.T, name string, profile stambhaProfile) (*StambhaDriver, string) {
	t.Helper()
	dataRoot := t.TempDir()
	drv := NewStambhaDriver(func() config.Config { return config.Config{DataRoot: dataRoot} }, driver.ConsoleFrameImages{})
	dir, err := drv.directory(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := driver.WriteOwnerDriver(dir, drv.ID()); err != nil {
		t.Fatal(err)
	}
	if err := driver.WriteVMRecord(dir, stambhaProfileName, profile); err != nil {
		t.Fatal(err)
	}
	return drv, dir
}

func TestSuperviseInstallContinuesRestoreAndBundleRepairToSetupAssistant(t *testing.T) {
	drv, dir := setupSupervisedVMFixture(t, "arm-zero", stambhaProfile{
		USBImage:  "installer.raw",
		Disk:      "system.raw",
		MemoryMiB: 16384,
		CPUs:      8,
		Display:   true,
		HostedGPU: true,
		Restore: &stambhaInstall{
			BootVolume:         "installed-boot",
			Started:            true,
			DevelopmentRestore: true,
		},
	})
	serialPath := filepath.Join(dir, "serial.log")
	if err := os.WriteFile(serialPath, []byte(
		"INSTALL STAGE step=restore_system_image elapsed=50 s image=unknown\n"+
			developmentRestoreCompleteMarker+"\n"+
			"STELA RESTART code=0x15\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	currentPID := 0
	starts := 0
	appendSerial := func(text string) {
		f, err := os.OpenFile(serialPath, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}

	err := drv.SuperviseInstall(context.Background(), "arm-zero", SuperviseOptions{
		StopAtFrameReady: true,
		PollInterval:     5 * time.Millisecond,
		LivePID: func(string) (int, error) {
			return currentPID, nil
		},
		StartNext: func(context.Context) error {
			starts++
			saved, err := readStambhaProfile(dir)
			if err != nil {
				return err
			}
			// Simulate StambhaDriver.Start updating post-restore boot offsets.
			if err := preparePostRestoreBoot(dir, &saved, false); err != nil {
				return err
			}
			switch starts {
			case 1:
				if saved.Restore != nil || saved.USBImage != "" || saved.BootVolume != "installed-boot" || !saved.GuestNet {
					t.Fatalf("installer was not detached before boot #2: %+v", saved)
				}
				if saved.InstallState == nil || saved.InstallState.Stage != InstallStageFirstBoot {
					t.Fatalf("expected first_boot stage, got %+v", saved.InstallState)
				}
				// Boot #2 writes bundle repair marker and exits immediately.
				appendSerial("BOOT macOS, single-user to repair the Metal plugin\nBUNDLE REPAIR directories created; restarting\nSTELA RESTART code=0x15\n")
				currentPID = 0
			case 2:
				if saved.InstallState == nil || saved.InstallState.Stage != InstallStageSetupAssistant || !saved.InstallState.RepairRestarted {
					t.Fatalf("expected setup_assistant stage on boot #3, got %+v", saved.InstallState)
				}
				currentPID = 3003
				appendSerial("BOOT macOS (boot-volume=installed)\nHOST MEMORY free=15826M guest=9524M\nGUEST| RGFX: newUserClient type=5 from Language Chooser[288]\nGUEST| ReimsGraphics: present 81 shown, status 0 at 1661145059\n")
			default:
				t.Fatalf("unexpected extra automatic start #%d", starts)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("SuperviseInstall failed: %v", err)
	}
	if starts != 2 || currentPID != 3003 {
		t.Fatalf("starts = %d, pid = %d; want 2 starts and running pid 3003", starts, currentPID)
	}

	// Once the user finishes Setup Assistant and Finder connects, InstallState clears.
	appendSerial("GUEST| RGFX: newUserClient type=5 from Finder[1690]\n")
	if err := drv.SuperviseInstall(context.Background(), "arm-zero", SuperviseOptions{
		PollInterval: 5 * time.Millisecond,
		LivePID:      func(string) (int, error) { return currentPID, nil },
	}); err != nil {
		t.Fatalf("SuperviseInstall to desktop failed: %v", err)
	}
	readyProfile, err := readStambhaProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if readyProfile.InstallState != nil || readyProfile.Restore != nil || readyProfile.USBImage != "" {
		t.Fatalf("expected clean ready profile, got %+v", readyProfile)
	}
}

func TestSuperviseInstallStopsOnFailuresAndNeverRestartsInstaller(t *testing.T) {
	cases := []struct {
		name       string
		devRestore bool
		runningPID int
		logText    string
		timeout    time.Duration
		wantSubstr string
		wantKilled bool
	}{
		{
			name:       "stela fatal",
			devRestore: true,
			runningPID: 101,
			logText:    "STELA FATAL: unhandled guest exception\n",
			wantSubstr: "STELA FATAL",
			wantKilled: true,
		},
		{
			name:       "install refused",
			devRestore: true,
			runningPID: 102,
			logText:    "INSTALL REFUSED: incompatible restore bundle\n",
			wantSubstr: "INSTALL REFUSED",
			wantKilled: true,
		},
		{
			name:       "stock fdr denied",
			devRestore: false,
			runningPID: 103,
			logText:    "GUEST| DeviceAuth get SCRT failed\n",
			wantSubstr: "FDR DeviceAuth",
			wantKilled: true,
		},
		{
			name:       "restore exited without marker",
			devRestore: true,
			runningPID: 0,
			logText:    "INSTALL STAGE step=format_media elapsed=25 s image=unknown\n",
			wantSubstr: "did not finish",
			wantKilled: false,
		},
		{
			name:       "restore timeout",
			devRestore: true,
			runningPID: 105,
			logText:    "INSTALL STAGE step=restore_system_image elapsed=50 s image=unknown\n",
			timeout:    15 * time.Millisecond,
			wantSubstr: "timed out",
			wantKilled: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drv, dir := setupSupervisedVMFixture(t, "arm-fail", stambhaProfile{
				USBImage: "installer.raw",
				Disk:     "system.raw",
				Restore: &stambhaInstall{
					BootVolume:         "installed-boot",
					Started:            true,
					DevelopmentRestore: tc.devRestore,
				},
			})
			if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(tc.logText), 0o600); err != nil {
				t.Fatal(err)
			}
			pid := tc.runningPID
			killed := false
			starts := 0
			now := time.Now()
			ticks := 0
			err := drv.SuperviseInstall(context.Background(), "arm-fail", SuperviseOptions{
				PollInterval:   5 * time.Millisecond,
				RestoreTimeout: tc.timeout,
				LivePID:        func(string) (int, error) { return pid, nil },
				KillProcess: func(string) error {
					killed = true
					pid = 0
					return nil
				},
				StartNext: func(context.Context) error {
					starts++
					return nil
				},
				Now: func() time.Time {
					ticks++
					return now.Add(time.Duration(ticks) * 20 * time.Millisecond)
				},
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantSubstr)
			}
			if tc.name == "restore exited without marker" && !errors.Is(err, errRestoreUnfinished) {
				t.Fatalf("expected errRestoreUnfinished, got %T: %v", err, err)
			}
			if tc.name != "restore exited without marker" && errors.Is(err, errRestoreUnfinished) {
				t.Fatalf("refusal/fatal/timeout %q must not match errRestoreUnfinished: %v", tc.name, err)
			}
			if starts != 0 {
				t.Fatalf("must never restart after failure, got %d starts", starts)
			}
			if killed != tc.wantKilled {
				t.Fatalf("killed = %v, want %v", killed, tc.wantKilled)
			}
			saved, rerr := readStambhaProfile(dir)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if saved.Restore == nil || !strings.Contains(saved.Restore.LastError, tc.wantSubstr) {
				t.Fatalf("expected persisted LastError containing %q, got %+v", tc.wantSubstr, saved.Restore)
			}
		})
	}
}

func TestSuperviseInstallWatchdogResetAndBetweenStepRecovery(t *testing.T) {
	drv, dir := setupSupervisedVMFixture(t, "arm-wdt", stambhaProfile{
		BootVolume: "installed-boot",
		Disk:       "system.raw",
		GuestNet:   true,
		InstallState: &stambhaInstallState{
			Stage:           InstallStageSetupAssistant,
			RepairRestarted: true,
		},
	})
	if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(
		"BOOT macOS (boot-volume=installed)\n"+
			"GUEST| ReimsGraphics: present 81 shown, status 0\n"+
			"STOP reset: Restart: apple-wdt: watchdog mechanism deadline passed: reset requested\n"+
			"STELA RESTART code=0x15\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	starts := 0
	err := drv.SuperviseInstall(context.Background(), "arm-wdt", SuperviseOptions{
		PollInterval: 5 * time.Millisecond,
		LivePID:      func(string) (int, error) { return 0, nil },
		StartNext: func(context.Context) error {
			starts++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("watchdog exit should settle cleanly without error, got %v", err)
	}
	if starts != 0 {
		t.Fatalf("watchdog reset must not auto-restart unattended VM, got %d starts", starts)
	}
	saved, err := readStambhaProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.InstallState == nil || saved.InstallState.LastNotice != "watchdog_reset" {
		t.Fatalf("expected watchdog_reset notice, got %+v", saved.InstallState)
	}

	// Simulate client crash after first_boot bundle-repair exit: preparePostRestoreBoot recovers to setup_assistant.
	crashProfile := stambhaProfile{
		BootVolume: "installed-boot",
		Disk:       "system.raw",
		GuestNet:   true,
		InstallState: &stambhaInstallState{
			Stage: InstallStageFirstBoot,
		},
	}
	if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(
		"BOOT macOS, single-user to repair the Metal plugin\n"+
			"BUNDLE REPAIR directories created; restarting\n"+
			"STELA RESTART code=0x15\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := preparePostRestoreBoot(dir, &crashProfile, false); err != nil {
		t.Fatal(err)
	}
	if crashProfile.InstallState == nil || crashProfile.InstallState.Stage != InstallStageSetupAssistant || !crashProfile.InstallState.RepairRestarted {
		t.Fatalf("expected recovery into setup_assistant, got %+v", crashProfile.InstallState)
	}
}

func TestSuperviseInstallSilenceTimeoutAndLongRunningActiveRestore(t *testing.T) {
	t.Run("silent serial log fails and kills restore", func(t *testing.T) {
		base := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
		drv, dir := setupSupervisedVMFixture(t, "arm-silent", stambhaProfile{
			USBImage: "installer.raw",
			Disk:     "system.raw",
			Restore: &stambhaInstall{
				BootVolume:         "installed-boot",
				Started:            true,
				DevelopmentRestore: true,
				StartedAt:          base.Format(time.RFC3339),
			},
		})
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(
			"INSTALL STAGE step=restore_system_image elapsed=120 s image=1024/10752 MiB (9%)\n",
		), 0o600); err != nil {
			t.Fatal(err)
		}
		pid := 4100
		killed := false
		cur := base
		err := drv.SuperviseInstall(context.Background(), "arm-silent", SuperviseOptions{
			PollInterval: 5 * time.Millisecond,
			LivePID: func(string) (int, error) {
				cur = cur.Add(7 * time.Minute)
				return pid, nil
			},
			KillProcess: func(string) error {
				killed = true
				pid = 0
				return nil
			},
			Now: func() time.Time { return cur },
		})
		if err == nil || !strings.Contains(err.Error(), "restoring") || !strings.Contains(err.Error(), "serial log silent for 20 minutes") {
			t.Fatalf("error = %v, want restoring stage silence message", err)
		}
		if !killed {
			t.Fatal("expected silent restore process to be killed")
		}
	})

	t.Run("restore older than half of cap that keeps writing is not stopped", func(t *testing.T) {
		startedAt := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
		cur := startedAt.Add(2*time.Hour + 30*time.Minute) // > half of 4h DefaultRestoreTimeout
		drv, dir := setupSupervisedVMFixture(t, "arm-hdd", stambhaProfile{
			USBImage:  "installer.raw",
			Disk:      "system.raw",
			MemoryMiB: 16384,
			CPUs:      8,
			Display:   true,
			HostedGPU: true,
			Restore: &stambhaInstall{
				BootVolume:         "installed-boot",
				Started:            true,
				DevelopmentRestore: true,
				StartedAt:          startedAt.Format(time.RFC3339),
			},
		})
		serialPath := filepath.Join(dir, "serial.log")
		if err := os.WriteFile(serialPath, []byte(
			"INSTALL STAGE step=restore_system_image elapsed=9000 s image=5000/10752 MiB (46%)\n",
		), 0o600); err != nil {
			t.Fatal(err)
		}
		appendSerial := func(text string) {
			f, err := os.OpenFile(serialPath, os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString(text); err != nil {
				t.Fatal(err)
			}
		}

		pid := 5100
		polls := 0
		killed := false
		starts := 0
		err := drv.SuperviseInstall(context.Background(), "arm-hdd", SuperviseOptions{
			StopAtFirstFrame: true,
			PollInterval:     5 * time.Millisecond,
			LivePID: func(string) (int, error) {
				if pid == 5100 {
					polls++
					cur = cur.Add(10 * time.Minute)
					if polls < 4 {
						appendSerial("INSTALL STAGE step=restore_system_image elapsed=9600 s image=7000/10752 MiB (65%)\n")
						return pid, nil
					}
					appendSerial("DEVELOPMENT INSTALL ledger=Dict({\"AMRError\": Integer(0)})\n" +
						developmentRestoreCompleteMarker + "\nSTELA RESTART code=0x15\n")
					pid = 0
					return 0, nil
				}
				return pid, nil
			},
			KillProcess: func(string) error {
				killed = true
				return nil
			},
			StartNext: func(context.Context) error {
				starts++
				saved, err := readStambhaProfile(dir)
				if err != nil {
					return err
				}
				if err := preparePostRestoreBoot(dir, &saved, false); err != nil {
					return err
				}
				if starts == 1 {
					appendSerial("BOOT macOS, single-user to repair the Metal plugin\nBUNDLE REPAIR directories created; restarting\nSTELA RESTART code=0x15\n")
					pid = 0
				} else {
					pid = 5103
					appendSerial("BOOT macOS (boot-volume=installed)\nGUEST| ReimsGraphics: present 1 shown, status 0\n")
				}
				return nil
			},
			Now: func() time.Time { return cur },
		})
		if err != nil {
			t.Fatalf("active long restore should finish cleanly, got %v", err)
		}
		if killed {
			t.Fatal("active long restore must not be killed")
		}
		if starts != 2 || pid != 5103 {
			t.Fatalf("starts = %d, pid = %d; want 2 starts and running pid 5103", starts, pid)
		}
	})
}

func TestStockRestoreMeasuredRefusalMessage(t *testing.T) {
	measuredLog := strings.Join([]string{
		`GUEST| [07:14:00.0304-GMT]{5>7} CHECKPOINT FAILURE:(FAILURE:53) (null):[0x0634] fdr_recover D(AMFDRDataHTTPLoadPersistent failed)`,
		`INSTALL ledger=Dict({"AMRError": Integer(53), "Checkpoint Stats": Dict({})})`,
		`INSTALL REFUSED Refused { reason: Refusal(device final status is failure), request: Dict({"AMRError": Integer(53)}) }`,
		`STELA FATAL the install failed: device final status is failure`,
	}, "\n") + "\n"

	want := "Apple's restore service refused this virtual device (restore error 53); the standard restore did not complete in the measured setup — create the VM again with development restore mode on"

	prog, err := ParseInstallSerial(strings.NewReader(measuredLog), true, false, InstallStageRestoring)
	if err != nil {
		t.Fatal(err)
	}
	if prog.FailureReason != want {
		t.Fatalf("ParseInstallSerial FailureReason = %q, want %q", prog.FailureReason, want)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(measuredLog), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := stambhaProfile{
		USBImage: "installer.raw",
		Restore:  &stambhaInstall{BootVolume: "installed-boot", Started: true},
	}
	compErr := completeRestore(dir, &profile)
	if compErr == nil || compErr.Error() != want {
		t.Fatalf("completeRestore err = %v, want %q", compErr, want)
	}
}

func TestNeedsContinuationStopsOnRecordedErrorAndRecoversOnRetry(t *testing.T) {
	t.Run("restore and install stages respect LastError", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-err-gate", stambhaProfile{
			USBImage: "installer.raw",
			Disk:     "system.raw",
			Restore: &stambhaInstall{
				BootVolume:         "installed-boot",
				Started:            true,
				DevelopmentRestore: true,
			},
		})
		if cont, err := drv.NeedsContinuation("arm-err-gate"); err != nil || !cont {
			t.Fatalf("NeedsContinuation without restore error = (%v, %v), want (true, nil)", cont, err)
		}
		if auto, err := drv.NeedsAutoContinue("arm-err-gate"); err != nil || !auto {
			t.Fatalf("NeedsAutoContinue without restore error = (%v, %v), want (true, nil)", auto, err)
		}

		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			USBImage: "installer.raw",
			Disk:     "system.raw",
			Restore: &stambhaInstall{
				BootVolume:         "installed-boot",
				Started:            true,
				DevelopmentRestore: true,
				LastError:          "ARM macOS restore timed out",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if cont, err := drv.NeedsContinuation("arm-err-gate"); err != nil || cont {
			t.Fatalf("NeedsContinuation with restore LastError = (%v, %v), want (false, nil)", cont, err)
		}
		if auto, err := drv.NeedsAutoContinue("arm-err-gate"); err != nil || auto {
			t.Fatalf("NeedsAutoContinue with restore LastError = (%v, %v), want (false, nil)", auto, err)
		}

		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			BootVolume: "installed-boot",
			Disk:       "system.raw",
			InstallState: &stambhaInstallState{
				Stage: InstallStageFirstBoot,
			},
		}); err != nil {
			t.Fatal(err)
		}
		if cont, err := drv.NeedsContinuation("arm-err-gate"); err != nil || !cont {
			t.Fatalf("NeedsContinuation without install_state error = (%v, %v), want (true, nil)", cont, err)
		}
		if auto, err := drv.NeedsAutoContinue("arm-err-gate"); err != nil || !auto {
			t.Fatalf("NeedsAutoContinue without first_boot error = (%v, %v), want (true, nil)", auto, err)
		}

		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			BootVolume: "installed-boot",
			Disk:       "system.raw",
			InstallState: &stambhaInstallState{
				Stage:     InstallStageFirstBoot,
				LastError: "ARM macOS exited during first-boot graphics setup; check the serial log",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if cont, err := drv.NeedsContinuation("arm-err-gate"); err != nil || cont {
			t.Fatalf("NeedsContinuation with install_state LastError = (%v, %v), want (false, nil)", cont, err)
		}
		if auto, err := drv.NeedsAutoContinue("arm-err-gate"); err != nil || auto {
			t.Fatalf("NeedsAutoContinue with install_state LastError = (%v, %v), want (false, nil)", auto, err)
		}
	})

	t.Run("first_boot retry clears LastError and restores continuation", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-retry-first", stambhaProfile{
			BootVolume: "installed-boot",
			Disk:       "system.raw",
			GuestNet:   true,
			InstallState: &stambhaInstallState{
				Stage:     InstallStageFirstBoot,
				LastError: "ARM macOS first-boot setup timed out",
			},
		})
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte("BOOT macOS, single-user to repair the Metal plugin\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cont, err := drv.NeedsContinuation("arm-retry-first"); err != nil || cont {
			t.Fatalf("NeedsContinuation before retry = (%v, %v), want (false, nil)", cont, err)
		}

		profile, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := preparePostRestoreBoot(dir, &profile, false); err != nil {
			t.Fatalf("preparePostRestoreBoot failed: %v", err)
		}
		saved, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if saved.InstallState == nil || saved.InstallState.Stage != InstallStageFirstBoot || saved.InstallState.LastError != "" {
			t.Fatalf("expected cleared first_boot LastError after retry, got %+v", saved.InstallState)
		}
		if cont, err := drv.NeedsContinuation("arm-retry-first"); err != nil || !cont {
			t.Fatalf("NeedsContinuation after first_boot retry = (%v, %v), want (true, nil)", cont, err)
		}
		if auto, err := drv.NeedsAutoContinue("arm-retry-first"); err != nil || !auto {
			t.Fatalf("NeedsAutoContinue after first_boot retry = (%v, %v), want (true, nil)", auto, err)
		}
	})

	t.Run("setup_assistant retry clears LastError and restores continuation", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-retry-setup", stambhaProfile{
			BootVolume: "installed-boot",
			Disk:       "system.raw",
			GuestNet:   true,
			InstallState: &stambhaInstallState{
				Stage:           InstallStageSetupAssistant,
				RepairRestarted: true,
				LastError:       "ARM macOS did not open its accelerated display window within the startup timeout",
			},
		})
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte("BOOT macOS (boot-volume=installed)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cont, err := drv.NeedsContinuation("arm-retry-setup"); err != nil || cont {
			t.Fatalf("NeedsContinuation before setup_assistant retry = (%v, %v), want (false, nil)", cont, err)
		}

		profile, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := preparePostRestoreBoot(dir, &profile, false); err != nil {
			t.Fatalf("preparePostRestoreBoot failed: %v", err)
		}
		saved, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if saved.InstallState == nil || saved.InstallState.Stage != InstallStageSetupAssistant || saved.InstallState.LastError != "" {
			t.Fatalf("expected cleared setup_assistant LastError after retry, got %+v", saved.InstallState)
		}
		if cont, err := drv.NeedsContinuation("arm-retry-setup"); err != nil || !cont {
			t.Fatalf("NeedsContinuation after setup_assistant retry = (%v, %v), want (true, nil)", cont, err)
		}
	})
}

func TestBeginRestoreRecordsHandleSerialOffset(t *testing.T) {
	_, dir := setupSupervisedVMFixture(t, "arm-begin-offset", stambhaProfile{
		USBImage: "installer.raw",
		Disk:     "system.raw",
		Restore: &stambhaInstall{
			BootVolume:         "installed-boot",
			DevelopmentRestore: true,
		},
	})
	writer, err := os.OpenFile(filepath.Join(dir, "serial.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	payload := strings.Repeat("HOST MEMORY guest=9088M\n", 32)
	if _, err := writer.WriteString(payload); err != nil {
		t.Fatal(err)
	}

	profile, err := readStambhaProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := beginRestore(dir, &profile); err != nil {
		t.Fatalf("beginRestore failed: %v", err)
	}
	if profile.Restore.LogOffset != int64(len(payload)) || !profile.Restore.Started {
		t.Fatalf("Restore after beginRestore = %+v, want LogOffset=%d and Started=true", profile.Restore, len(payload))
	}
}

func TestStartRetriesUnfinishedRestoreAndKeepsRefusalsAndPromotion(t *testing.T) {
	writeInstallMedia := func(t *testing.T, vmDir string) (installerPath, diskPath, bootDir string) {
		t.Helper()
		installDir := filepath.Join(vmDir, "install")
		bootDir = filepath.Join(installDir, "installed-boot")
		if err := os.MkdirAll(filepath.Join(bootDir, "EFI", "stela"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bootDir, "EFI", "stela", "stela.cfg"), []byte("--system\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		installerPath = filepath.Join(installDir, "installer.raw")
		diskPath = filepath.Join(installDir, "system.raw")
		if err := os.WriteFile(installerPath, []byte("installer-media"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(diskPath, []byte("incomplete-system-disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		return installerPath, diskPath, bootDir
	}

	t.Run("restore exit without marker resets and runs again on Start", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-retry-unfinished", stambhaProfile{
			MemoryMiB: 16384,
			CPUs:      8,
			Display:   true,
			HostedGPU: true,
			Accel:     "tcg",
		})
		installerPath, diskPath, bootDir := writeInstallMedia(t, dir)
		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			USBImage:  installerPath,
			Disk:      diskPath,
			MediaBus:  "nvme",
			MemoryMiB: 16384,
			CPUs:      8,
			Display:   true,
			HostedGPU: true,
			Accel:     "tcg",
			Restore: &stambhaInstall{
				BootVolume:         bootDir,
				Started:            true,
				DevelopmentRestore: true,
				StartedAt:          "2026-12-08T05:00:00Z",
				LastError:          errRestoreUnfinished.Error(),
			},
		}); err != nil {
			t.Fatal(err)
		}
		firstAttempt := strings.Join([]string{
			"INSTALL STAGE step=restore_system_image elapsed=248 s image=1179/10752 MiB (10%)",
			"STOP reset: Restart: apple-wdt: watchdog mechanism deadline passed: reset requested",
			"STELA RESTART code=0x15",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(firstAttempt), 0o600); err != nil {
			t.Fatal(err)
		}

		shownBefore, err := drv.Show(context.Background(), "arm-retry-unfinished")
		if err != nil {
			t.Fatal(err)
		}
		if shownBefore.DriverData["install_error"] != errRestoreUnfinished.Error() || shownBefore.DriverData["restore_retry_pending"] != true {
			t.Fatalf("Show before retry = %+v", shownBefore.DriverData)
		}

		// StambhaDriver.Start resets the unfinished restore profile to not-started and clears
		// LastError before reaching runtime lookup (which returns ErrNoActiveRuntime in TempDir).
		_, startErr := drv.Start(context.Background(), driver.StartRequest{
			Ref: driver.NewVMRef(drv.ID(), "arm-retry-unfinished"),
		})
		if !errors.Is(startErr, rt.ErrNoActiveRuntime) {
			t.Fatalf("Start err = %v, want ErrNoActiveRuntime after resetting unfinished restore", startErr)
		}
		afterReset, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if afterReset.Restore == nil || afterReset.Restore.Started || afterReset.Restore.LastError != "" || afterReset.Restore.UserStopped {
			t.Fatalf("expected clean not-started restore profile, got %+v", afterReset.Restore)
		}
		if afterReset.USBImage != installerPath || afterReset.BootVolume != "" {
			t.Fatalf("installer media must stay attached for retry: %+v", afterReset)
		}

		// Completing the launch path via beginRestore records the new log offset and restores continuation.
		if err := beginRestore(dir, &afterReset); err != nil {
			t.Fatal(err)
		}
		if !afterReset.Restore.Started || afterReset.Restore.LogOffset != int64(len(firstAttempt)) || afterReset.Restore.LastError != "" {
			t.Fatalf("Restore after beginRestore = %+v, want Started=true and LogOffset=%d", afterReset.Restore, len(firstAttempt))
		}
		if cont, err := drv.NeedsContinuation("arm-retry-unfinished"); err != nil || !cont {
			t.Fatalf("NeedsContinuation after retry start = (%v, %v), want (true, nil)", cont, err)
		}
		shownAfter, err := drv.Show(context.Background(), "arm-retry-unfinished")
		if err != nil {
			t.Fatal(err)
		}
		if _, hasErr := shownAfter.DriverData["install_error"]; hasErr {
			t.Fatalf("old install_error must be gone after retry start, got %+v", shownAfter.DriverData)
		}
	})

	t.Run("exit with INSTALL REFUSED keeps refusing on Start and starts nothing", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-refused", stambhaProfile{
			MemoryMiB: 16384,
			CPUs:      8,
			Accel:     "tcg",
		})
		installerPath, diskPath, bootDir := writeInstallMedia(t, dir)
		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			USBImage:  installerPath,
			Disk:      diskPath,
			MediaBus:  "nvme",
			MemoryMiB: 16384,
			CPUs:      8,
			Accel:     "tcg",
			Restore: &stambhaInstall{
				BootVolume:         bootDir,
				Started:            true,
				DevelopmentRestore: true,
				LastError:          "ARM macOS restore refused: INSTALL REFUSED: incompatible restore bundle",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte("INSTALL REFUSED: incompatible restore bundle\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, startErr := drv.Start(context.Background(), driver.StartRequest{
			Ref: driver.NewVMRef(drv.ID(), "arm-refused"),
		})
		if startErr == nil || errors.Is(startErr, errRestoreUnfinished) || errors.Is(startErr, rt.ErrNoActiveRuntime) || !strings.Contains(startErr.Error(), "INSTALL REFUSED") {
			t.Fatalf("Start after INSTALL REFUSED = %v, want refusal error", startErr)
		}
		if _, err := os.Stat(filepath.Join(dir, "stambha-process.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("nothing must start after refusal, stat stambha-process.json = %v", err)
		}
		saved, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Restore == nil || !saved.Restore.Started || !strings.Contains(saved.Restore.LastError, "INSTALL REFUSED") {
			t.Fatalf("refusal state must stay sticky, got %+v", saved.Restore)
		}
	})

	t.Run("promoted VM boots installed system and never re-attaches installer", func(t *testing.T) {
		drv, dir := setupSupervisedVMFixture(t, "arm-promoted", stambhaProfile{
			MemoryMiB: 16384,
			CPUs:      8,
			Display:   true,
			HostedGPU: true,
			Accel:     "tcg",
		})
		installerPath, diskPath, bootDir := writeInstallMedia(t, dir)
		if err := driver.WriteVMRecord(dir, stambhaProfileName, stambhaProfile{
			USBImage:  installerPath,
			Disk:      diskPath,
			MediaBus:  "nvme",
			MemoryMiB: 16384,
			CPUs:      8,
			Display:   true,
			HostedGPU: true,
			Accel:     "tcg",
			Restore: &stambhaInstall{
				BootVolume:         bootDir,
				Started:            true,
				DevelopmentRestore: true,
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "serial.log"), []byte(developmentRestoreCompleteMarker+"\nSTELA RESTART code=0x15\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// First Start after completion marker promotes to installed boot and detaches installer.raw.
		_, startErr := drv.Start(context.Background(), driver.StartRequest{
			Ref: driver.NewVMRef(drv.ID(), "arm-promoted"),
		})
		if !errors.Is(startErr, rt.ErrNoActiveRuntime) {
			t.Fatalf("Start on completed restore = %v, want ErrNoActiveRuntime after promotion", startErr)
		}
		promoted, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if promoted.Restore != nil || promoted.USBImage != "" || promoted.BootVolume != bootDir || !promoted.GuestNet {
			t.Fatalf("expected promoted installed profile without installer, got %+v", promoted)
		}
		if promoted.InstallState == nil || promoted.InstallState.Stage != InstallStageFirstBoot {
			t.Fatalf("expected first_boot InstallState after promotion, got %+v", promoted.InstallState)
		}

		// Subsequent Start never re-attaches the installer even if serial.log grows without markers.
		_, secondErr := drv.Start(context.Background(), driver.StartRequest{
			Ref: driver.NewVMRef(drv.ID(), "arm-promoted"),
		})
		if !errors.Is(secondErr, rt.ErrNoActiveRuntime) {
			t.Fatalf("second Start on promoted VM = %v, want ErrNoActiveRuntime", secondErr)
		}
		afterSecond, err := readStambhaProfile(dir)
		if err != nil {
			t.Fatal(err)
		}
		if afterSecond.Restore != nil || afterSecond.USBImage != "" || afterSecond.BootVolume != bootDir {
			t.Fatalf("promoted VM must never re-attach installer: %+v", afterSecond)
		}
	})
}
