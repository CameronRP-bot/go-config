package config

import (
	"path"
	"testing"
	"time"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteAccessDefaultIsOff(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)

	ra := DefaultRemoteAccess()
	require.NoError(t, conf.Unmarshal(RemoteAccessKey, &ra))
	assert.True(t, ra.EnabledUntil.IsZero())
	assert.False(t, ra.Enabled(time.Now()))
}

func TestRemoteAccessEnabled(t *testing.T) {
	until := time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC)
	ra := RemoteAccess{EnabledUntil: until}
	assert.True(t, ra.Enabled(until.Add(-time.Second)))
	assert.False(t, ra.Enabled(until), "off at exactly enabled-until")
	assert.False(t, ra.Enabled(until.Add(time.Second)))
	assert.False(t, RemoteAccess{}.Enabled(time.Now()), "zero value is off")
}

// Setting a field the way `cacophony-config -w remote-access.enabled-until=...` does.
func TestRemoteAccessSetField(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)

	require.NoError(t, conf.SetField(RemoteAccessKey, "enabled-until", "2026-11-28T18:00:00+13:00", false))
	require.NoError(t, conf.Write())

	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	var ra RemoteAccess
	require.NoError(t, conf.Unmarshal(RemoteAccessKey, &ra))
	want := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	assert.True(t, want.Equal(ra.EnabledUntil), "got %s", ra.EnabledUntil)
	assert.False(t, ra.Updated.IsZero(), "setting a field updates the section's updated time")
}

func TestRemoteAccessEmptyStringIsOff(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)

	require.NoError(t, conf.SetField(RemoteAccessKey, "enabled-until", "2026-11-28T18:00:00+13:00", false))
	require.NoError(t, conf.SetField(RemoteAccessKey, "enabled-until", "", false))
	require.NoError(t, conf.Write())

	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	var ra RemoteAccess
	require.NoError(t, conf.Unmarshal(RemoteAccessKey, &ra))
	assert.False(t, ra.Enabled(time.Now()))
}

func TestRemoteAccessInvalidTime(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)

	assert.Error(t, conf.SetField(RemoteAccessKey, "enabled-until", "tomorrow", false))
	assert.Error(t, conf.SetField(RemoteAccessKey, "enabled-until", "2026-11-28 18:00", false))
}

// Hand-edited files: quoted times and "" should work too.
func TestRemoteAccessReadsStrings(t *testing.T) {
	tests := []struct {
		file string
		want time.Time
	}{
		{"[remote-access]\nenabled-until = 2026-11-28T18:00:00+13:00\n", time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)},
		{"[remote-access]\nenabled-until = \"2026-11-28T18:00:00+13:00\"\n", time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)},
		{"[remote-access]\nenabled-until = \"\"\n", time.Time{}},
		{"[windows]\nstart-recording = \"12:00\"\n", time.Time{}},
	}
	for _, tt := range tests {
		func() {
			defer newFs(t, "")()
			require.NoError(t, afero.WriteFile(fs, path.Join(DefaultConfigDir, ConfigFileName), []byte(tt.file), 0644))
			conf, err := New(DefaultConfigDir)
			require.NoError(t, err)
			ra, err := conf.RemoteAccess()
			require.NoError(t, err, tt.file)
			assert.True(t, tt.want.Equal(ra.EnabledUntil), "%q: got %s", tt.file, ra.EnabledUntil)
		}()
	}

	defer newFs(t, "")()
	require.NoError(t, afero.WriteFile(fs, path.Join(DefaultConfigDir, ConfigFileName), []byte("[remote-access]\nenabled-until = \"tomorrow\"\n"), 0644))
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	_, err = conf.RemoteAccess()
	assert.Error(t, err)
}

// The section's updated time keeps fractions of a second, like the other sections.
func TestRemoteAccessUpdatedKeepsFractions(t *testing.T) {
	defer newFs(t, "")()
	updated := time.Date(2026, 12, 10, 9, 30, 0, 123456789, time.UTC)
	defer func(n func() time.Time) { now = n }(now)
	now = func() time.Time { return updated }

	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	require.NoError(t, conf.SetField(RemoteAccessKey, "enabled-until", "2026-12-11T09:30:00Z", false))
	require.NoError(t, conf.Write())

	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	ra, err := conf.RemoteAccess()
	require.NoError(t, err)
	assert.True(t, updated.Equal(ra.Updated), "got %v", ra.Updated)
	assert.True(t, time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC).Equal(ra.EnabledUntil))
}
