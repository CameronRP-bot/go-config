package remoteaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	config "github.com/TheCacophonyProject/go-config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAction(t *testing.T) {
	tests := []struct {
		want  bool
		state string
		act   string
	}{
		{true, stateRunning, ""},
		{true, stateStarting, ""},
		{true, stateStopped, "up"},
		{true, "NeedsLogin", "not-enrolled"},
		{true, "NeedsMachineAuth", "not-enrolled"},
		{true, "NoState", "not-enrolled"},
		{false, stateRunning, "down"},
		{false, stateStarting, "down"},
		{false, stateStopped, ""},
		{false, "NeedsLogin", ""},
		{false, "NoState", ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.act, action(tt.want, tt.state), "want=%v state=%s", tt.want, tt.state)
	}
}

func TestNextCheck(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, checkInterval, nextCheck(now, time.Time{}), "off")
	assert.Equal(t, checkInterval, nextCheck(now, now.Add(-time.Hour)), "expired")
	assert.Equal(t, checkInterval, nextCheck(now, now.Add(time.Hour)), "turns off later")
	assert.Equal(t, 10*time.Second, nextCheck(now, now.Add(10*time.Second)), "turns off before the next interval")
}

func TestParseBackendState(t *testing.T) {
	state, err := parseBackendState([]byte(`{"Version":"1.104.7","BackendState":"Stopped","Self":{}}`))
	require.NoError(t, err)
	assert.Equal(t, "Stopped", state)

	_, err = parseBackendState([]byte(`not json`))
	assert.Error(t, err)
	_, err = parseBackendState([]byte(`{}`))
	assert.Error(t, err)
}

type fakeTailscale struct {
	state    string
	stateErr error
	upErr    error
	calls    []string
}

func (f *fakeTailscale) State(context.Context) (string, error) { return f.state, f.stateErr }

func (f *fakeTailscale) Up(context.Context) error {
	f.calls = append(f.calls, "up")
	if f.upErr == nil {
		f.state = stateRunning
	}
	return f.upErr
}

func (f *fakeTailscale) Down(context.Context) error {
	f.calls = append(f.calls, "down")
	f.state = stateStopped
	return nil
}

type testWatcher struct {
	*watcher
	ts     *fakeTailscale
	events []map[string]any
	dir    string
}

func newTestWatcher(t *testing.T, state string, now time.Time) *testWatcher {
	tw := &testWatcher{ts: &fakeTailscale{state: state}, dir: t.TempDir()}
	tw.watcher = &watcher{
		configDir: tw.dir,
		tailscale: tw.ts,
		now:       func() time.Time { return now },
		addEvent:  func(d map[string]any) { tw.events = append(tw.events, d) },
	}
	return tw
}

func (tw *testWatcher) writeConfig(t *testing.T, contents string) {
	require.NoError(t, os.WriteFile(filepath.Join(tw.dir, config.ConfigFileName), []byte(contents), 0644))
}

var testNow = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func TestCheckBringsUpWhileEnabled(t *testing.T) {
	tw := newTestWatcher(t, stateStopped, testNow)
	tw.writeConfig(t, "[remote-access]\nenabled-until = 2026-11-28T12:00:00Z\n")

	ra := tw.check(context.Background())
	assert.True(t, ra.Enabled(testNow))
	assert.Equal(t, []string{"up"}, tw.ts.calls)
	require.Len(t, tw.events, 1)
	assert.Equal(t, "up", tw.events[0]["action"])
	assert.Equal(t, "2026-11-28T12:00:00Z", tw.events[0]["enabledUntil"])

	// Already up: nothing more to do.
	tw.check(context.Background())
	assert.Equal(t, []string{"up"}, tw.ts.calls)
	assert.Len(t, tw.events, 1)
}

func TestCheckBringsDownWhenExpired(t *testing.T) {
	tw := newTestWatcher(t, stateRunning, testNow)
	tw.writeConfig(t, "[remote-access]\nenabled-until = 2026-11-27T11:59:59Z\n")

	tw.check(context.Background())
	assert.Equal(t, []string{"down"}, tw.ts.calls)
	require.Len(t, tw.events, 1)
	assert.Equal(t, "down", tw.events[0]["action"])
}

func TestCheckQuotedTime(t *testing.T) {
	tw := newTestWatcher(t, stateStopped, testNow)
	tw.writeConfig(t, "[remote-access]\nenabled-until = \"2026-11-28T12:00:00Z\"\n")

	tw.check(context.Background())
	assert.Equal(t, []string{"up"}, tw.ts.calls)
}

func TestCheckBringsDownWithNoSection(t *testing.T) {
	tw := newTestWatcher(t, stateRunning, testNow)
	tw.writeConfig(t, "[windows]\nstart-recording = \"-30m\"\n")

	tw.check(context.Background())
	assert.Equal(t, []string{"down"}, tw.ts.calls)
}

func TestCheckLeavesEnrolmentAlone(t *testing.T) {
	tw := newTestWatcher(t, "NeedsLogin", testNow)
	tw.writeConfig(t, "")

	tw.check(context.Background())
	assert.Empty(t, tw.ts.calls)
	assert.Empty(t, tw.events)
}

func TestCheckReportsNotEnrolledOnce(t *testing.T) {
	tw := newTestWatcher(t, "NeedsLogin", testNow)
	tw.writeConfig(t, "[remote-access]\nenabled-until = 2026-11-28T12:00:00Z\n")

	tw.check(context.Background())
	tw.check(context.Background())
	assert.Empty(t, tw.ts.calls)
	require.Len(t, tw.events, 1, "the same problem is only reported once")
	assert.Equal(t, "not-enrolled", tw.events[0]["problem"])
}

func TestCheckReportsFailedUp(t *testing.T) {
	tw := newTestWatcher(t, stateStopped, testNow)
	tw.ts.upErr = errors.New("boom")
	tw.writeConfig(t, "[remote-access]\nenabled-until = 2026-11-28T12:00:00Z\n")

	tw.check(context.Background())
	require.Len(t, tw.events, 1)
	assert.Equal(t, "error", tw.events[0]["action"])
	assert.Equal(t, "up", tw.events[0]["problem"])
}

func TestCheckTreatsUnreadableConfigAsOffAfterRetries(t *testing.T) {
	tw := newTestWatcher(t, stateRunning, testNow)
	tw.writeConfig(t, "this is [not toml")

	for range maxConfigReadFailures - 1 {
		tw.check(context.Background())
	}
	assert.Empty(t, tw.ts.calls, "a single bad read doesn't change anything")

	tw.check(context.Background())
	assert.Equal(t, []string{"down"}, tw.ts.calls)
}

func TestCheckTailscaleNotInstalled(t *testing.T) {
	tw := newTestWatcher(t, "", testNow)
	tw.ts.stateErr = errNotInstalled
	tw.writeConfig(t, "[remote-access]\nenabled-until = 2026-11-28T12:00:00Z\n")

	tw.check(context.Background())
	tw.check(context.Background())
	assert.Empty(t, tw.ts.calls)
	assert.Empty(t, tw.events, "a device without Tailscale doesn't report an error")

	// Once Tailscale is installed it's used straight away.
	tw.ts.stateErr = nil
	tw.ts.state = stateStopped
	tw.check(context.Background())
	assert.Equal(t, []string{"up"}, tw.ts.calls)
}

func TestTailscaleCLINotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := tailscaleCLI{}.State(context.Background())
	assert.ErrorIs(t, err, errNotInstalled)
}
