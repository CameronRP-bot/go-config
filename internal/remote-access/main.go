/*
cacophony-remote-access - turn the device's remote access (Tailscale) on and
off to match the remote-access section of the config.

Remote access is on while the current time is before remote-access.enabled-until
and off otherwise. This service brings Tailscale up or down to match, so access
turns itself off when that time passes. It doesn't log in or enrol the device;
that's done once when Tailscale is installed.

Copyright 2026, The Cacophony Project

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <http://www.gnu.org/licenses/>.
*/

package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/TheCacophonyProject/event-reporter/v3/eventclient"
	config "github.com/TheCacophonyProject/go-config"
	"github.com/TheCacophonyProject/go-utils/logging"
	"github.com/alexflint/go-arg"
	"github.com/rjeczalik/notify"
)

const (
	// How often to check even when nothing has changed. This catches the clock
	// being corrected, and Tailscale being brought up by hand while access is off.
	checkInterval = time.Minute
	// Wait this long after a config file change before checking, so a burst of
	// writes only causes one check.
	configChangeDelay = 2 * time.Second
	// Treat remote access as off after this many config reads fail in a row,
	// so a broken config can't leave access on. One failed read is usually just
	// the file being rewritten, so isn't enough on its own.
	maxConfigReadFailures = 3
	commandTimeout        = 30 * time.Second
	eventType             = "remoteAccess"
)

var (
	log     = logging.NewLogger("info")
	version = "<not set>"
)

type Args struct {
	ConfigDir string `arg:"-c,--config" help:"path to configuration directory"`
	logging.LogArgs
}

var defaultArgs = Args{
	ConfigDir: config.DefaultConfigDir,
}

func procArgs(input []string) (Args, error) {
	args := defaultArgs

	parser, err := arg.NewParser(arg.Config{}, &args)
	if err != nil {
		return Args{}, err
	}
	err = parser.Parse(input)
	if errors.Is(err, arg.ErrHelp) {
		parser.WriteHelp(os.Stdout)
		os.Exit(0)
	}
	if errors.Is(err, arg.ErrVersion) {
		fmt.Println(version)
		os.Exit(0)
	}
	return args, err
}

func Run(inputArgs []string, ver string) error {
	version = ver
	args, err := procArgs(inputArgs)
	if err != nil {
		return fmt.Errorf("failed to parse args: %v", err)
	}
	log = logging.NewLogger(args.LogLevel)
	log.Println("Starting Cacophony Remote Access Service")
	log.Info("Running version: ", version)

	w := &watcher{
		configDir: args.ConfigDir,
		tailscale: tailscaleCLI{},
		now:       time.Now,
		addEvent:  addEvent,
	}

	configChanged := watchConfigFile(args.ConfigDir)
	for {
		ra := w.check(context.Background())
		select {
		case <-configChanged:
			log.Info("Config file changed")
		case <-time.After(nextCheck(w.now(), ra.EnabledUntil)):
		}
	}
}

// nextCheck returns how long to wait before the next check: the regular
// interval, or less if remote access is due to turn off before then.
func nextCheck(now, enabledUntil time.Time) time.Duration {
	wait := checkInterval
	if untilOff := enabledUntil.Sub(now); untilOff > 0 && untilOff < wait {
		wait = untilOff
	}
	return wait
}

// watchConfigFile returns a channel that receives after the config file
// changes. If the file can't be watched, the channel never receives and the
// regular checks still apply.
func watchConfigFile(configDir string) <-chan struct{} {
	changed := make(chan struct{}, 1)
	configFile := filepath.Join(configDir, config.ConfigFileName)
	fsEvents := make(chan notify.EventInfo, 16)
	if err := notify.Watch(configFile, fsEvents,
		notify.Write, notify.Create, notify.Rename, notify.Remove); err != nil {
		log.Errorf("Failed to watch %s, relying on regular checks: %v", configFile, err)
		return changed
	}
	go func() {
		for range fsEvents {
			// Wait for the writes to finish, then drop the events that came in meanwhile.
			time.Sleep(configChangeDelay)
			for len(fsEvents) > 0 {
				<-fsEvents
			}
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}()
	return changed
}

// Tailscale backend states, from `tailscale status --json` (BackendState).
const (
	stateRunning  = "Running"
	stateStarting = "Starting"
	stateStopped  = "Stopped"
)

type tailscale interface {
	State(ctx context.Context) (string, error)
	Up(ctx context.Context) error
	Down(ctx context.Context) error
}

type watcher struct {
	configDir string
	tailscale tailscale
	now       func() time.Time
	addEvent  func(details map[string]any)

	configReadFailures int
	// Last problem reported, so the same one isn't logged and reported every minute.
	lastProblem string
}

// check reads the config and brings Tailscale up or down to match it. It
// returns the remote-access settings it used.
func (w *watcher) check(ctx context.Context) config.RemoteAccess {
	ra, err := readRemoteAccess(w.configDir)
	if err != nil {
		w.configReadFailures++
		if w.configReadFailures < maxConfigReadFailures {
			log.Warnf("Failed to read remote-access config, will try again: %v", err)
			return config.RemoteAccess{}
		}
		w.problem("config", fmt.Sprintf("Failed to read remote-access config, treating remote access as off: %v", err))
		ra = config.RemoteAccess{}
	} else {
		w.configReadFailures = 0
	}

	now := w.now()
	want := ra.Enabled(now)

	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	state, err := w.tailscale.State(ctx)
	if errors.Is(err, errNotInstalled) {
		// Not an error: most devices aren't set up for remote access. Log it
		// once, and keep checking in case Tailscale is installed later.
		if w.lastProblem != "not-installed" {
			w.lastProblem = "not-installed"
			log.Info("Tailscale is not installed, so there's nothing to turn on or off")
		}
		return ra
	}
	if err != nil {
		w.problem("state", fmt.Sprintf("Failed to get the Tailscale state: %v", err))
		return ra
	}

	switch act := action(want, state); act {
	case "up":
		w.apply(ctx, act, w.tailscale.Up, ra, state)
	case "down":
		w.apply(ctx, act, w.tailscale.Down, ra, state)
	case "not-enrolled":
		w.problem("not-enrolled", fmt.Sprintf(
			"Remote access is on until %s but Tailscale can't connect (state %q). Has the device been enrolled?",
			ra.EnabledUntil.Format(time.RFC3339), state))
	default:
		w.lastProblem = ""
	}
	return ra
}

// action returns what to do for the wanted remote access and the current
// Tailscale state: "up", "down", "not-enrolled" or "" for nothing.
func action(want bool, state string) string {
	switch {
	case want && (state == stateRunning || state == stateStarting):
		return ""
	case want && state == stateStopped:
		return "up"
	case want:
		// NeedsLogin, NeedsMachineAuth or NoState: `tailscale up` can't help.
		return "not-enrolled"
	case state == stateRunning || state == stateStarting:
		return "down"
	default:
		// Already stopped, or not logged in, so nothing can connect. Leave
		// enrolment alone so this doesn't fight a `tailscale up --auth-key`.
		return ""
	}
}

func (w *watcher) apply(ctx context.Context, act string, run func(context.Context) error, ra config.RemoteAccess, state string) {
	details := map[string]any{
		"action":       act,
		"enabledUntil": formatTime(ra.EnabledUntil),
		"stateBefore":  state,
	}
	if err := run(ctx); err != nil {
		w.problem(act, fmt.Sprintf("Failed to bring Tailscale %s: %v", act, err))
		return
	}
	w.lastProblem = ""
	if ra.EnabledUntil.IsZero() {
		log.Printf("Brought Tailscale %s (remote access is off)", act)
	} else {
		log.Printf("Brought Tailscale %s (remote access enabled until %s)", act, formatTime(ra.EnabledUntil))
	}
	w.addEvent(details)
}

// problem logs and reports a problem, unless it's the same kind as the last one.
func (w *watcher) problem(kind, msg string) {
	if kind == w.lastProblem {
		log.Debug(msg)
		return
	}
	w.lastProblem = kind
	log.Error(msg)
	w.addEvent(map[string]any{"action": "error", "problem": kind, "error": msg})
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func readRemoteAccess(configDir string) (config.RemoteAccess, error) {
	conf, err := config.New(configDir)
	if err != nil {
		return config.RemoteAccess{}, err
	}
	return conf.RemoteAccess()
}

func addEvent(details map[string]any) {
	err := eventclient.AddEvent(eventclient.Event{
		Timestamp: time.Now(),
		Type:      eventType,
		Details:   details,
	})
	if err != nil {
		log.Errorf("Failed to add %s event: %v", eventType, err)
	}
}
