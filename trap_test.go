package config

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTrapValidate(t *testing.T) {
	assert.NoError(t, trapValidateFunc(DefaultTrap()))
	// Just some of the keys, as when setting part of the section.
	assert.NoError(t, trapValidateFunc(map[string]any{"default-state": TrapSafe}))
	assert.NoError(t, trapValidateFunc(map[string]any{
		"default-state":   TrapSafe,
		"target-species":  map[string]any{"possum": 80},
		"protect-species": map[string]any{"kiwi": 100, "bird": 0},
		"trap-duration":   "5m",
		"config":          map[string]any{"cage_doors": 2},
	}))

	for name, invalid := range map[string]map[string]any{
		"default state":     {"default-state": "maybe"},
		"confidence":        {"target-species": map[string]any{"possum": 101}},
		"negative":          {"protect-species": map[string]any{"kiwi": -1}},
		"empty species":     {"target-species": map[string]any{"": 80}},
		"duration":          {"protect-duration": "soon"},
		"negative duration": {"trap-duration": "-1m"},
		"trap and protect":  {"target-species": map[string]any{"kiwi": 80}, "protect-species": map[string]any{"kiwi": 80}},
		// SetFromMap converts a JSON string first; set as is, it couldn't be read back.
		"config":      {"config": `{"cage_doors": 2}`},
		"unknown key": {"not-a-key": true},
	} {
		assert.Error(t, trapValidateFunc(invalid), name)
	}
}

func TestSetTrap(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)

	// SetFromMap takes the config as a JSON string.
	require.NoError(t, conf.SetFromMap(TrapKey, map[string]any{"config": `{"cage_doors": 2}`}, false))
	require.NoError(t, conf.SetMultipleSections(map[string]any{
		"trap": map[string]any{
			"target-species": map[string]any{"possum": 80, "cat": 80},
		},
	}))
	require.NoError(t, conf.SetFromMap(TrapKey, map[string]any{
		"default-state":  TrapSafe,
		"target-species": map[string]any{"possum": 70},
	}, false))
	require.Error(t, conf.SetFromMap(TrapKey, map[string]any{"default-state": "maybe"}, false))

	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	// Readers start from the defaults, for what the config leaves out.
	trap := DefaultTrap()
	require.NoError(t, conf.Unmarshal(TrapKey, &trap))
	assert.Equal(t, TrapSafe, trap.DefaultState)
	// Species maps are replaced, not added to.
	assert.Equal(t, map[string]int32{"possum": 70}, trap.TargetSpecies)
	assert.Equal(t, map[string]any{"cage_doors": float64(2)}, trap.Config)
	assert.Equal(t, time.Minute, trap.TrapDuration, "default")
	assert.Equal(t, time.Minute, trap.ProtectDuration, "default")

	// Durations as Sidekick sends them.
	require.NoError(t, conf.SetMultipleSections(map[string]any{
		"trap": map[string]any{"trap-duration": "5m", "protect-duration": "1h"},
	}))
	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	trap = DefaultTrap()
	require.NoError(t, conf.Unmarshal(TrapKey, &trap))
	assert.Equal(t, 5*time.Minute, trap.TrapDuration)
	assert.Equal(t, time.Hour, trap.ProtectDuration)
	assert.Equal(t, map[string]int32{"possum": 70}, trap.TargetSpecies)
}

func TestTrapSettingsNotInComms(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	// They are all in the trap section now.
	for _, key := range []string{"trap-enabled-by-default", "trap-species", "trap-duration", "protect-species", "protect-duration"} {
		assert.Error(t, conf.SetFromMap(CommsKey, map[string]any{key: "1m"}, false), key)
	}
}

const legacyCommsConfig = `
[comms]
enable = true
comms-out = "%s"
trap-enabled-by-default = false
trap-duration = "5m"

[comms.trap-species]
possum = 80

[comms.protect-species]
kiwi = 90
`

func migrate(t *testing.T, commsOut string) (Comms, Trap) {
	newFsWithConfig(t, strings.Replace(legacyCommsConfig, "%s", commsOut, 1))
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	migrated, err := conf.MigrateLegacyComms()
	require.NoError(t, err)
	assert.True(t, migrated)

	// Written, so that a later read has them.
	conf, err = New(DefaultConfigDir)
	require.NoError(t, err)
	comms, trap := DefaultComms(), DefaultTrap()
	require.NoError(t, conf.Unmarshal(CommsKey, &comms))
	require.NoError(t, conf.Unmarshal(TrapKey, &trap))
	migrated, err = conf.MigrateLegacyComms()
	require.NoError(t, err)
	assert.False(t, migrated, "nothing left to migrate")
	return comms, trap
}

func TestMigrateLegacyCommsForATrap(t *testing.T) {
	comms, trap := migrate(t, "simple")
	assert.Nil(t, comms.TargetSpecies)
	assert.True(t, comms.Enable)
	assert.Equal(t, map[string]int32{"possum": 80}, trap.TargetSpecies)
	assert.Equal(t, map[string]int32{"kiwi": 90}, trap.ProtectSpecies)
	assert.Equal(t, TrapSafe, trap.DefaultState)
	assert.Equal(t, 5*time.Minute, trap.TrapDuration)
}

func TestMigrateLegacyCommsRenamesUART(t *testing.T) {
	comms, _ := migrate(t, "uart")
	assert.Equal(t, CommsOutTrapControl, comms.CommsOut)
}

func TestMigrateLegacyCommsForATESL(t *testing.T) {
	comms, trap := migrate(t, CommsOutAtESL)
	assert.Equal(t, map[string]int32{"possum": 80}, comms.TargetSpecies)
	assert.Nil(t, trap.TargetSpecies)
	assert.Equal(t, map[string]int32{"kiwi": 90}, trap.ProtectSpecies)
}

func TestMigrateLegacyCommsLeavesTrapSettingsBe(t *testing.T) {
	newFsWithConfig(t, "[comms]\ncomms-out = \"simple\"\n[comms.trap-species]\npossum = 80\n[trap]\ndefault-state = \"armed\"\n[trap.target-species]\ncat = 50\n")
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	_, err = conf.MigrateLegacyComms()
	require.NoError(t, err)
	trap := DefaultTrap()
	require.NoError(t, conf.Unmarshal(TrapKey, &trap))
	assert.Equal(t, map[string]int32{"cat": 50}, trap.TargetSpecies)
}

func TestCommsTargetSpecies(t *testing.T) {
	defer newFs(t, "")()
	conf, err := New(DefaultConfigDir)
	require.NoError(t, err)
	require.NoError(t, conf.SetFromMap(CommsKey, map[string]any{"target-species": map[string]any{"cat": 70}}, false))
	comms := DefaultComms()
	require.NoError(t, conf.Unmarshal(CommsKey, &comms))
	assert.Equal(t, map[string]int32{"cat": 70}, comms.TargetSpecies)
}
