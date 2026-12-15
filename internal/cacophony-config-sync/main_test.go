package cacophonyconfigsync

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"testing"
	"time"

	config "github.com/TheCacophonyProject/go-config"
	"github.com/TheCacophonyProject/go-config/configtest"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMapServerSettingsToConfig(t *testing.T) {
	syncService := &SyncService{}

	testCases := []struct {
		name           string
		serverSettings map[string]interface{}
		expected       map[string]interface{}
	}{
		{
			name: "Map Windows settings",
			serverSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"stopRecording":  "-30m",
					"updated":        "2023-08-22T10:00:00Z",
				},
			},
			expected: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+30m",
					"stop-recording":  "-30m",
					"updated":         time.Date(2023, 8, 22, 10, 0, 0, 0, time.UTC),
				},
			},
		},
		{
			name: "Map Location settings",
			serverSettings: map[string]interface{}{
				"location": map[string]interface{}{
					"lat": "12.345",
					"lng": "67.89",
				},
			},
			expected: map[string]interface{}{
				"location": map[string]interface{}{
					"latitude":  "12.345",
					"longitude": "67.89",
				},
			},
		},
		{
			name:           "Empty server settings",
			serverSettings: map[string]interface{}{},
			expected:       map[string]interface{}{},
		},
		{
			name: "Unknown section",
			serverSettings: map[string]interface{}{
				"unknown": map[string]interface{}{
					"key": "value",
				},
			},
			expected: map[string]interface{}{},
		},
		{
			name: "Map Audio Recording settings",
			serverSettings: map[string]interface{}{
				"audioRecording": map[string]interface{}{
					"audioMode": "AudioOnly",
					"audioSeed": 42,
					"updated":   "2023-09-01T12:00:00Z",
				},
			},
			expected: map[string]interface{}{
				"audio-recording": map[string]interface{}{
					"audio-mode":  "AudioOnly",
					"random-seed": 42,
					"updated":     time.Date(2023, 9, 1, 12, 0, 0, 0, time.UTC),
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := syncService.mapServerSettingsToConfig(tc.serverSettings)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestFilterUnchangedSettings(t *testing.T) {
	syncService := &SyncService{}

	now := time.Now()
	past := now.Add(-1 * time.Hour)
	future := now.Add(1 * time.Hour)

	testCases := []struct {
		name           string
		mappedSettings map[string]interface{}
		deviceSettings map[string]interface{}
		expected       map[string]interface{}
	}{
		{
			name: "No changes",
			mappedSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+30m",
					"updated":         now,
				},
			},
			deviceSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"updated":        now,
				},
			},
			expected: map[string]interface{}{},
		},
		{
			name: "Updated time is older",
			mappedSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+30m",
					"updated":         past,
				},
			},
			deviceSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"updated":        now,
				},
			},
			expected: map[string]interface{}{},
		},
		{
			name: "Updated time is newer",
			mappedSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+40m",
					"updated":         future,
				},
			},
			deviceSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"updated":        now,
				},
			},
			expected: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+40m",
					"updated":         future,
				},
			},
		},
		{
			name: "New section",
			mappedSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+30m",
					"updated":         now,
				},
				"location": map[string]interface{}{
					"latitude":  12.345,
					"longitude": 67.890,
				},
			},
			deviceSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"updated":        now,
				},
			},
			expected: map[string]interface{}{
				"location": map[string]interface{}{
					"latitude":  12.345,
					"longitude": 67.890,
				},
			},
		},
		{
			name: "Ignore unknown sections",
			mappedSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"start-recording": "+30m",
					"updated":         now,
				},
				"unknown": map[string]interface{}{
					"key":     "value",
					"updated": now,
				},
			},
			deviceSettings: map[string]interface{}{
				"windows": map[string]interface{}{
					"startRecording": "+30m",
					"updated":        now,
				},
			},
			expected: map[string]interface{}{},
		},
		{
			name: "Audio Recording settings updated",
			mappedSettings: map[string]interface{}{
				"audio-recording": map[string]interface{}{
					"audio-mode":  "AudioAndThermal",
					"random-seed": 123,
					"updated":     future,
				},
			},
			deviceSettings: map[string]interface{}{
				"audioRecording": map[string]interface{}{
					"audioMode": "AudioOnly",
					"audioSeed": 42,
					"updated":   now,
				},
			},
			expected: map[string]interface{}{
				"audio-recording": map[string]interface{}{
					"audio-mode":  "AudioAndThermal",
					"random-seed": 123,
					"updated":     future,
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := syncService.filterUnchangedSettings(tc.mappedSettings, tc.deviceSettings)
			assert.Equal(t, tc.expected, result)
		})
	}
}

type fakeAPIClient struct {
	deviceID int
}

func (f *fakeAPIClient) DeviceID() int { return f.deviceID }

func (f *fakeAPIClient) GetDeviceSettings() (map[string]any, error) { return nil, nil }

func (f *fakeAPIClient) UpdateDeviceSettings(map[string]any) (map[string]any, error) {
	return nil, nil
}

// newDeviceConfig makes a config for a device with the given id, in an in-memory fs.
func newDeviceConfig(t *testing.T, deviceID int) *config.Config {
	fs := afero.NewMemMapFs()
	config.SetFs(fs)
	configFile := path.Join(configDir, config.ConfigFileName)
	lockFile, cleanup := configtest.WriteConfigFromBytes(t, []byte(fmt.Sprintf("[device]\nid = %d\n", deviceID)), configFile, fs)
	t.Cleanup(cleanup)
	config.SetLockFilePath(lockFile)
	conf, err := config.New(configDir)
	require.NoError(t, err)
	return conf
}

func TestCheckDeviceID(t *testing.T) {
	clientsMade := 0
	defaultNewAPIClient := newAPIClient
	newAPIClient = func() (CacophonyAPIInterface, error) {
		clientsMade++
		return &fakeAPIClient{deviceID: 2}, nil
	}
	t.Cleanup(func() { newAPIClient = defaultNewAPIClient })

	// Same device: keeps the client.
	syncService := &SyncService{apiClient: &fakeAPIClient{deviceID: 1}, config: newDeviceConfig(t, 1)}
	require.NoError(t, syncService.checkDeviceID())
	assert.Equal(t, 0, clientsMade)
	assert.Equal(t, 1, syncService.apiClient.DeviceID())

	// Reregistered as device 2: authenticates as it.
	syncService.config = newDeviceConfig(t, 2)
	require.NoError(t, syncService.checkDeviceID())
	assert.Equal(t, 1, clientsMade)
	assert.Equal(t, 2, syncService.apiClient.DeviceID())
}

func TestIsEmptyValue(t *testing.T) {
	for _, v := range []any{nil, "", 0, int64(0), uint32(0), float32(0), float64(0), time.Time{}, []any{}, map[string]any{}} {
		assert.True(t, isEmptyValue(v), "%T(%v)", v, v)
	}
	for _, v := range []any{false, true, "a", 1, int64(1), uint32(1), float64(0.5), time.Now(), []any{1}, map[string]any{"a": 1}} {
		assert.False(t, isEmptyValue(v), "%T(%v)", v, v)
	}
}

func TestWholeNumberIn(t *testing.T) {
	validate := wholeNumberIn(0, math.MaxUint32)
	for _, v := range []any{0, uint32(7), float64(42), float64(math.MaxUint32)} {
		assert.NoError(t, validate(v), "%T(%v)", v, v)
	}
	for _, v := range []any{-1, float64(-1), float64(1.5), float64(math.MaxUint32 + 1), "42", nil} {
		assert.Error(t, validate(v), "%T(%v)", v, v)
	}
}

// fakeSettingsAPI keeps device settings as the API does: sections replace the
// API's when their `updated` is newer, or either has none, and come back as JSON.
type fakeSettingsAPI struct {
	settings map[string]any
	uploaded map[string]any
}

func (f *fakeSettingsAPI) DeviceID() int { return 1 }

func (f *fakeSettingsAPI) GetDeviceSettings() (map[string]any, error) { return asJSON(f.settings), nil }

func (f *fakeSettingsAPI) UpdateDeviceSettings(settings map[string]any) (map[string]any, error) {
	f.uploaded = asJSON(settings)
	if f.settings == nil {
		f.settings = map[string]any{}
	}
	for key, incoming := range f.uploaded {
		current, ok := f.settings[key].(map[string]any)
		incomingUpdated, incomingOk := incoming.(map[string]any)["updated"].(string)
		currentUpdated, currentOk := current["updated"].(string)
		if !ok || !incomingOk || !currentOk || parseTime(incomingUpdated).After(parseTime(currentUpdated)) {
			f.settings[key] = incoming
		}
	}
	return asJSON(f.settings), nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func asJSON(m map[string]any) map[string]any {
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

// syncFs is the in-memory fs of the last newSyncService.
var syncFs afero.Fs

// newSyncService syncs a config file with the given content, as device 1, with
// fake API settings.
func newSyncService(t *testing.T, content string, apiSettings map[string]any) (*SyncService, *fakeSettingsAPI) {
	fs := afero.NewMemMapFs()
	syncFs = fs
	config.SetFs(fs)
	configFile := path.Join(configDir, config.ConfigFileName)
	lockFile, cleanup := configtest.WriteConfigFromBytes(t, []byte("[device]\nid = 1\n"+content), configFile, fs)
	t.Cleanup(cleanup)
	config.SetLockFilePath(lockFile)
	conf, err := config.New(configDir)
	require.NoError(t, err)
	api := &fakeSettingsAPI{settings: asJSON(apiSettings)}
	return &SyncService{apiClient: api, config: conf}, api
}

func unmarshalSection[T any](t *testing.T, s *SyncService, key string) T {
	var section T
	require.NoError(t, s.config.Reload())
	require.NoError(t, s.config.Unmarshal(key, &section))
	return section
}

const (
	older = "2025-01-01T00:00:00Z"
	newer = "2025-06-01T00:00:00.123Z"
)

func TestSyncAppliesNewerAPISettings(t *testing.T) {
	s, api := newSyncService(t, `
[thermal-recorder]
max-secs = 300
use-low-power-mode = false
updated = `+older+`
[windows]
start-recording = "-30m"
stop-recording = "+30m"
updated = `+older+`
`, map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": true, "updated": newer},
		"windows":          map[string]any{"startRecording": "22:00", "stopRecording": "06:00", "updated": newer},
		"audioRecording":   map[string]any{"audioMode": "AudioOnly", "audioSeed": 42, "updated": newer},
	})
	require.NoError(t, s.sync())

	thermal := unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey)
	assert.True(t, thermal.UseLowPowerMode)
	assert.Equal(t, 300, thermal.MaxSecs, "fields that aren't synced are kept")
	windows := unmarshalSection[config.Windows](t, s, config.WindowsKey)
	assert.Equal(t, "22:00", windows.StartRecording)
	assert.Equal(t, "06:00", windows.StopRecording)
	assert.True(t, windows.Updated.After(parseTime(newer)), "applying settings marks them as updated by the device")
	audio := unmarshalSection[config.AudioRecording](t, s, config.AudioRecordingKey)
	assert.Equal(t, "AudioOnly", audio.AudioMode)
	assert.Equal(t, uint32(42), audio.AudioSeed)
	// The device's older sections don't replace the API's.
	assert.Equal(t, true, api.settings["thermalRecording"].(map[string]any)["useLowPowerMode"])
}

func TestSyncUploadsNewerDeviceSettings(t *testing.T) {
	s, api := newSyncService(t, `
[thermal-recorder]
use-low-power-mode = false
updated = `+newer+`
[windows]
start-recording = "09:00"
stop-recording = "17:00"
updated = `+newer+`
[audio-recording]
audio-mode = "AudioAndThermal"
random-seed = 0
updated = `+newer+`
`, map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": true, "updated": older},
		"windows":          map[string]any{"startRecording": "22:00", "stopRecording": "06:00", "updated": older},
		"audioRecording":   map[string]any{"audioMode": "AudioOnly", "audioSeed": 42, "updated": older},
	})
	require.NoError(t, s.sync())

	assert.Equal(t, map[string]any{
		// false is sent, so that the API can be changed to it.
		"thermalRecording": map[string]any{"useLowPowerMode": false, "instantClassify": false, "updated": "2025-06-01T00:00:00.123Z"},
		"windows":          map[string]any{"startRecording": "09:00", "stopRecording": "17:00", "updated": "2025-06-01T00:00:00.123Z"},
		// A zero seed is left out, as it is when the portal hasn't set one.
		"audioRecording": map[string]any{"audioMode": "AudioAndThermal", "updated": "2025-06-01T00:00:00.123Z"},
	}, api.uploaded)
	assert.Equal(t, api.uploaded, api.settings)
	windows := unmarshalSection[config.Windows](t, s, config.WindowsKey)
	assert.Equal(t, "09:00", windows.StartRecording)
	assert.Equal(t, parseTime(newer), windows.Updated, "the device's settings are left as they were")
}

func TestSyncInstantClassifyFromAPI(t *testing.T) {
	// Medium power mode is low power mode with instant classify.
	s, _ := newSyncService(t, `
[thermal-recorder]
use-low-power-mode = false
instant-classify = false
updated = `+older+`
`, map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": true, "instantClassify": true, "updated": newer},
	})
	require.NoError(t, s.sync())
	thermal := unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey)
	assert.True(t, thermal.UseLowPowerMode)
	assert.True(t, thermal.InstantClassify)
}

func TestSyncInstantClassifyToAPI(t *testing.T) {
	s, api := newSyncService(t, `
[thermal-recorder]
use-low-power-mode = true
instant-classify = true
updated = `+newer+`
`, map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": false, "instantClassify": false, "updated": older},
	})
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": true, "instantClassify": true, "updated": "2025-06-01T00:00:00.123Z"},
	}, api.uploaded)
}

func TestSyncSkipsSectionsNeverUpdated(t *testing.T) {
	// Sections without an `updated` time have only defaults, so aren't sent.
	s, api := newSyncService(t, `
[windows]
start-recording = "09:00"
stop-recording = "17:00"
`, nil)
	require.NoError(t, s.sync())
	assert.Empty(t, api.uploaded)
}

func TestSyncBatteryFromPortal(t *testing.T) {
	// The portal sets a chemistry and cell count.
	s, api := newSyncService(t, "", map[string]any{
		"battery": map[string]any{"chemistry": "lipo", "manualCellCount": 3, "updated": older},
	})
	require.NoError(t, s.sync())
	battery := unmarshalSection[config.Battery](t, s, config.BatteryKey)
	assert.Equal(t, "lipo", battery.Chemistry)
	assert.Equal(t, 3, battery.ManualCellCount)
	assert.True(t, battery.IsManuallyConfigured())

	// Then "Auto-detect", which leaves both out.
	api.settings["battery"] = map[string]any{"updated": time.Now().Add(time.Hour).Format(time.RFC3339Nano)}
	require.NoError(t, s.sync())
	battery = unmarshalSection[config.Battery](t, s, config.BatteryKey)
	assert.Equal(t, "", battery.Chemistry)
	assert.Equal(t, 0, battery.ManualCellCount)
	assert.False(t, battery.IsManuallyConfigured())

	// Just a chemistry, with the cell count detected.
	api.settings["battery"] = map[string]any{"chemistry": "li-ion", "updated": time.Now().Add(2 * time.Hour).Format(time.RFC3339Nano)}
	require.NoError(t, s.sync())
	battery = unmarshalSection[config.Battery](t, s, config.BatteryKey)
	assert.Equal(t, "li-ion", battery.Chemistry)
	assert.Equal(t, 0, battery.ManualCellCount)
	assert.True(t, battery.IsManuallyConfigured())
}

func TestSyncBatteryToPortal(t *testing.T) {
	s, api := newSyncService(t, `
[battery]
chemistry = "lifepo4"
manual-cell-count = 4
manually-configured = true
updated = `+newer+`
`, nil)
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{"chemistry": "lifepo4", "manualCellCount": float64(4), "updated": "2025-06-01T00:00:00.123Z"}, api.uploaded["battery"])

	// When not manually configured, the device detects the battery, whatever
	// chemistry and cell count are left in the config.
	s, api = newSyncService(t, `
[battery]
chemistry = "lifepo4"
manual-cell-count = 4
manually-configured = false
updated = `+newer+`
`, nil)
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{"updated": "2025-06-01T00:00:00.123Z"}, api.uploaded["battery"])
}

func TestSyncIgnoresInvalidAPISettings(t *testing.T) {
	deviceConfig := `
[windows]
start-recording = "09:00"
stop-recording = "17:00"
updated = ` + older + `
[audio-recording]
audio-mode = "AudioOnly"
random-seed = 7
updated = ` + older + `
[battery]
chemistry = "lipo"
manual-cell-count = 3
manually-configured = true
updated = ` + older + `
`
	for name, invalid := range map[string]map[string]any{
		"window":     {"windows": map[string]any{"startRecording": "soon", "stopRecording": "17:00", "updated": newer}},
		"seed":       {"audioRecording": map[string]any{"audioMode": "Disabled", "audioSeed": -1, "updated": newer}},
		"big seed":   {"audioRecording": map[string]any{"audioMode": "Disabled", "audioSeed": 5e9, "updated": newer}},
		"chemistry":  {"battery": map[string]any{"chemistry": "unobtainium", "updated": newer}},
		"cell count": {"battery": map[string]any{"chemistry": "lipo", "manualCellCount": 2.5, "updated": newer}},
	} {
		t.Run(name, func(t *testing.T) {
			// Along with a valid section, which is still applied.
			invalid["thermalRecording"] = map[string]any{"useLowPowerMode": true, "updated": newer}
			s, _ := newSyncService(t, deviceConfig, invalid)
			require.NoError(t, s.sync())

			assert.True(t, unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey).UseLowPowerMode)
			windows := unmarshalSection[config.Windows](t, s, config.WindowsKey)
			assert.Equal(t, []string{"09:00", "17:00"}, []string{windows.StartRecording, windows.StopRecording})
			audio := unmarshalSection[config.AudioRecording](t, s, config.AudioRecordingKey)
			assert.Equal(t, "AudioOnly", audio.AudioMode)
			assert.Equal(t, uint32(7), audio.AudioSeed)
			battery := unmarshalSection[config.Battery](t, s, config.BatteryKey)
			assert.Equal(t, "lipo", battery.Chemistry)
			assert.Equal(t, 3, battery.ManualCellCount)
		})
	}
}

func TestSyncTrapFromPortal(t *testing.T) {
	// The trap's own config, sent to it by tc2-hat-comms, and the durations
	// aren't synced.
	s, api := newSyncService(t, `
[trap]
config = {cage_doors = 2}
trap-duration = "5m"
protect-duration = "1h"
updated = `+older+`
`, map[string]any{
		"trap": map[string]any{
			"defaultState": "safe",
			"target":       map[string]any{"possum": 80, "cat": 75},
			"protect":      map[string]any{"kiwi": 80},
			"updated":      newer,
		},
	})
	require.NoError(t, s.sync())
	trap := unmarshalSection[config.Trap](t, s, config.TrapKey)
	assert.Equal(t, config.TrapSafe, trap.DefaultState)
	assert.Equal(t, map[string]int32{"possum": 80, "cat": 75}, trap.TargetSpecies)
	assert.Equal(t, map[string]int32{"kiwi": 80}, trap.ProtectSpecies)
	assert.Equal(t, map[string]any{"cage_doors": int64(2)}, trap.Config)

	// A species is removed, and the protect list left out, which clears it.
	api.settings["trap"] = map[string]any{
		"defaultState": "armed",
		"target":       map[string]any{"possum": 80},
		"updated":      time.Now().Add(time.Hour).Format(time.RFC3339Nano),
	}
	require.NoError(t, s.sync())
	trap = unmarshalSection[config.Trap](t, s, config.TrapKey)
	assert.Equal(t, config.TrapArmed, trap.DefaultState)
	assert.Equal(t, map[string]int32{"possum": 80}, trap.TargetSpecies)
	assert.Empty(t, trap.ProtectSpecies)
	assert.Equal(t, map[string]any{"cage_doors": int64(2)}, trap.Config)
	assert.Equal(t, 5*time.Minute, trap.TrapDuration)
	assert.Equal(t, time.Hour, trap.ProtectDuration)
}

func TestSyncTrapToPortal(t *testing.T) {
	s, api := newSyncService(t, `
[trap]
default-state = "safe"
target-species = {possum = 80, rodent = 60}
config = {cage_doors = 2}
updated = `+newer+`
`, map[string]any{
		"trap": map[string]any{"target": map[string]any{"cat": 80}, "updated": older},
	})
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{
		"defaultState": "safe",
		"target":       map[string]any{"possum": float64(80), "rodent": float64(60)},
		// The API requires both lists, so an empty one is sent too.
		"protect": map[string]any{},
		"updated": "2025-06-01T00:00:00.123Z",
	}, api.uploaded["trap"])
	assert.Equal(t, api.uploaded["trap"], api.settings["trap"])

	// Just the time on the device, with the default state.
	s, api = newSyncService(t, `
[trap]
updated = `+newer+`
`, nil)
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{
		"defaultState": "armed",
		"target":       map[string]any{},
		"protect":      map[string]any{},
		"updated":      "2025-06-01T00:00:00.123Z",
	}, api.uploaded["trap"])
}

func TestSyncIgnoresInvalidAPITrapSettings(t *testing.T) {
	deviceConfig := `
[trap]
default-state = "safe"
target-species = {possum = 80}
updated = ` + older + `
`
	for name, invalid := range map[string]map[string]any{
		"default state":       {"defaultState": "maybe"},
		"confidence too high": {"target": map[string]any{"possum": 101}},
		"negative confidence": {"protect": map[string]any{"kiwi": -1}},
		"fractional":          {"target": map[string]any{"possum": 80.5}},
		"confidence string":   {"target": map[string]any{"possum": "high"}},
		"species list":        {"target": []any{"possum"}},
		"trap and protect":    {"target": map[string]any{"kiwi": 80}, "protect": map[string]any{"kiwi": 80}},
	} {
		t.Run(name, func(t *testing.T) {
			invalid["updated"] = newer
			s, _ := newSyncService(t, deviceConfig, map[string]any{"trap": invalid})
			require.NoError(t, s.sync())

			trap := unmarshalSection[config.Trap](t, s, config.TrapKey)
			assert.Equal(t, config.TrapSafe, trap.DefaultState)
			assert.Equal(t, map[string]int32{"possum": 80}, trap.TargetSpecies)
			assert.Empty(t, trap.ProtectSpecies)
		})
	}
}

func TestReadCurrentSettingsAfterSectionRemoved(t *testing.T) {
	s, _ := newSyncService(t, `
[windows]
start-recording = "09:00"
stop-recording = "17:00"
updated = `+older+`
`, nil)
	_, err := s.readCurrentSettings()
	require.NoError(t, err)

	configFile := path.Join(configDir, config.ConfigFileName)
	require.NoError(t, afero.WriteFile(syncFs, configFile, []byte("[device]\nid = 1\n"), 0o644))
	settings, err := s.readCurrentSettings()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"startRecording": "", "stopRecording": "", "updated": time.Time{}}, settings["windows"])
}

// writeCountingFs counts the times files are opened for writing.
type writeCountingFs struct {
	afero.Fs
	writes int
}

func (f *writeCountingFs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR) != 0 {
		f.writes++
	}
	return f.Fs.OpenFile(name, flag, perm)
}

func (f *writeCountingFs) Create(name string) (afero.File, error) {
	f.writes++
	return f.Fs.Create(name)
}

func TestSyncWritesConfigOnce(t *testing.T) {
	// Services restart or reload on each config change, so several sections
	// from the API are written together.
	s, _ := newSyncService(t, "", map[string]any{
		"thermalRecording": map[string]any{"useLowPowerMode": true, "updated": newer},
		"windows":          map[string]any{"startRecording": "22:00", "stopRecording": "06:00", "updated": newer},
		"audioRecording":   map[string]any{"audioMode": "AudioOnly", "updated": newer},
	})
	fs := &writeCountingFs{Fs: syncFs}
	config.SetFs(fs)
	require.NoError(t, s.sync())
	assert.Equal(t, 1, fs.writes)
	assert.True(t, unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey).UseLowPowerMode)
	assert.Equal(t, "22:00", unmarshalSection[config.Windows](t, s, config.WindowsKey).StartRecording)
	assert.Equal(t, "AudioOnly", unmarshalSection[config.AudioRecording](t, s, config.AudioRecordingKey).AudioMode)
}

func TestSyncDelayArg(t *testing.T) {
	args, err := procArgs(nil)
	require.NoError(t, err)
	assert.Equal(t, 10*time.Second, args.SyncDelay)
	args, err = procArgs([]string{"--sync-delay", "100ms"})
	require.NoError(t, err)
	assert.Equal(t, 100*time.Millisecond, args.SyncDelay)
}

func TestSyncDoesNotTakeTheSameSettings(t *testing.T) {
	// As after the device took the window from the API in the second the portal set
	// it: the config keeps times to the second, so the API's looks newer.
	s, api := newSyncService(t, `
[windows]
start-recording = "22:00"
stop-recording = "06:00"
updated = 2025-06-01T00:00:00Z
`, map[string]any{
		"windows": map[string]any{"startRecording": "22:00", "stopRecording": "06:00", "updated": "2025-06-01T00:00:00.500Z"},
	})
	configFile := path.Join(configDir, config.ConfigFileName)
	before, err := afero.ReadFile(syncFs, configFile)
	require.NoError(t, err)
	require.NoError(t, s.sync())
	after, err := afero.ReadFile(syncFs, configFile)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "the config isn't written again")

	// A change on the portal in the same second is still taken.
	api.settings["windows"] = map[string]any{"startRecording": "21:00", "stopRecording": "06:00", "updated": "2025-06-01T00:00:00.900Z"}
	require.NoError(t, s.sync())
	assert.Equal(t, "21:00", unmarshalSection[config.Windows](t, s, config.WindowsKey).StartRecording)
}

func TestSameSettings(t *testing.T) {
	trap := ConfigSections[len(ConfigSections)-1]
	require.Equal(t, "trap", trap.Name)
	device := map[string]any{
		"defaultState": "safe",
		"target":       map[string]int32{"possum": 80}, "protect": map[string]int32{},
	}
	// From the API, as JSON.
	same := map[string]any{"default-state": "safe", "target-species": map[string]any{"possum": 80.0}, "protect-species": map[string]any{}}
	assert.True(t, sameSettings(trap, same, device))
	// Only what the API gives is compared.
	assert.True(t, sameSettings(trap, map[string]any{"default-state": "safe"}, device))
	assert.False(t, sameSettings(trap, map[string]any{"target-species": map[string]any{"possum": 70.0}}, device))
	assert.False(t, sameSettings(trap, map[string]any{"default-state": "armed"}, device))
}

func TestSyncCommsFromPortal(t *testing.T) {
	// The portal enables comms with the trap-control output and sets every comms field.
	// Syncing should:
	//   - copy all the fields to the device's config.
	//   - turn on thermal-motion's run-classifier, but not postprocess, which only at-esl needs.
	//   - turn on thermal-recorder's instant-classify, since it is in low power mode and
	//     trap-control doesn't work in low power mode.
	s, _ := newSyncService(t, `
[comms]
enable = false
updated = `+older+`

[thermal-recorder]
use-low-power-mode = true
`, map[string]any{
		"comms": map[string]any{
			"enabled":         true,
			"mode":            "trap-control",
			"target":          map[string]any{"possum": 80},
			"bluetooth":       false,
			"powerOutput":     "comms-only",
			"powerUpDuration": "45s",
			"updated":         newer,
		},
	})
	require.NoError(t, s.sync())
	comms := unmarshalSection[config.Comms](t, s, config.CommsKey)
	assert.True(t, comms.Enable)
	assert.Equal(t, "trap-control", comms.CommsOut)
	assert.Equal(t, map[string]int32{"possum": 80}, comms.TargetSpecies)
	assert.Equal(t, "comms-only", comms.PowerOutput)
	assert.Equal(t, 45*time.Second, comms.PowerUpDuration)
	motion := unmarshalSection[config.ThermalMotion](t, s, config.ThermalMotionKey)
	assert.True(t, motion.RunClassifier)
	assert.False(t, motion.PostProcess)
	recorder := unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey)
	assert.True(t, recorder.UseLowPowerMode)
	assert.True(t, recorder.InstantClassify, "medium power")

	// at-esl postprocesses, and works in low power.
	s, _ = newSyncService(t, `
[comms]
updated = `+older+`

[thermal-recorder]
use-low-power-mode = true
`, map[string]any{
		"comms": map[string]any{"enabled": true, "mode": "at-esl", "updated": newer},
	})
	require.NoError(t, s.sync())
	motion = unmarshalSection[config.ThermalMotion](t, s, config.ThermalMotionKey)
	assert.True(t, motion.RunClassifier)
	assert.True(t, motion.PostProcess)
	assert.False(t, unmarshalSection[config.ThermalRecorder](t, s, config.ThermalRecorderKey).InstantClassify)

	// Disabled on the portal, with the species list left out, which clears it.
	s, _ = newSyncService(t, `
[comms]
enable = true
comms-out = "at-esl"
target-species = {cat = 50}
updated = `+older+`

[thermal-motion]
run-classifier = true
postprocess = true
`, map[string]any{
		"comms": map[string]any{"enabled": false, "mode": "at-esl", "updated": newer},
	})
	require.NoError(t, s.sync())
	comms = unmarshalSection[config.Comms](t, s, config.CommsKey)
	assert.False(t, comms.Enable)
	assert.Empty(t, comms.TargetSpecies)
	motion = unmarshalSection[config.ThermalMotion](t, s, config.ThermalMotionKey)
	assert.False(t, motion.RunClassifier)
	assert.False(t, motion.PostProcess)
}

func TestSyncCommsToPortal(t *testing.T) {
	s, api := newSyncService(t, `
[comms]
enable = true
comms-out = "uart"
target-species = {possum = 80}
power-output = "on"
power-up-duration = "30s"
updated = `+newer+`
`, map[string]any{
		"comms": map[string]any{"enabled": false, "updated": older},
	})
	require.NoError(t, s.sync())
	assert.Equal(t, map[string]any{
		"enabled": true,
		// Sidekick's uart is trap-control.
		"mode":            "trap-control",
		"target":          map[string]any{"possum": float64(80)},
		"powerOutput":     "on",
		"powerUpDuration": "30s",
		"bluetooth":       false,
		"updated":         "2025-06-01T00:00:00.123Z",
	}, api.uploaded["comms"])
}

func TestSyncIgnoresInvalidAPICommsSettings(t *testing.T) {
	deviceConfig := `
[comms]
enable = true
comms-out = "simple"
target-species = {possum = 80}
updated = ` + older + `
`
	for name, invalid := range map[string]map[string]any{
		"mode":              {"mode": "carrier-pigeon"},
		"power output":      {"powerOutput": "sometimes"},
		"duration":          {"powerUpDuration": "soon"},
		"negative duration": {"powerUpDuration": "-1s"},
		"confidence":        {"target": map[string]any{"possum": 101}},
	} {
		t.Run(name, func(t *testing.T) {
			invalid["enabled"] = false
			invalid["updated"] = newer
			s, _ := newSyncService(t, deviceConfig, map[string]any{"comms": invalid})
			require.NoError(t, s.sync())

			comms := unmarshalSection[config.Comms](t, s, config.CommsKey)
			assert.True(t, comms.Enable)
			assert.Equal(t, "simple", comms.CommsOut)
			assert.Equal(t, map[string]int32{"possum": 80}, comms.TargetSpecies)
		})
	}
}
