// go-config - Library for reading cacophony config files.
// Copyright (C) 2018, The Cacophony Project
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <http://www.gnu.org/licenses/>.

package config

import (
	"fmt"
	"slices"
	"time"
)

const CommsKey = "comms"

func init() {
	allSections[CommsKey] = section{
		key:         CommsKey,
		mapToStruct: commsMapToStruct,
		validate:    noValidateFunc,
		defaultValue: func() interface{} {
			return DefaultComms()
		},
		pointerValue: func() interface{} {
			return &Comms{}
		},
	}
}

type Comms struct {
	Enable    bool   `mapstructure:"enable"`
	CommsOut  string `mapstructure:"comms-out"` // "uart" or "high-low"
	Bluetooth bool   `mapstructure:"bluetooth"` // Bluetooth can only be enabled if UART is not in use.

	PowerOutput     string        `mapstructure:"power-output"`      // "on", "off", "comms-only"
	PowerUpDuration time.Duration `mapstructure:"power-up-duration"` // When PowerOutput is set to "comms-only" how long should it be powered up before sending data.

	// TargetSpecies are the species a non-trap output (at-esl) sends classifications of,
	// with the confidence needed for each. The trap outputs use the trap section's list.
	TargetSpecies map[string]int32 `mapstructure:"target-species"`

	// What a trap output does for the classifications is in the trap section.

	Updated any `mapstructure:"updated,omitempty"`
}

func DefaultComms() Comms {
	return Comms{
		Enable: false,
	}
}

func commsMapToStruct(m map[string]interface{}) (interface{}, error) {
	var s Comms
	if err := decodeStructFromMap(&s, m, nil); err != nil {
		return nil, err
	}
	return s, nil
}

// legacyCommsTrapKeys are the trap settings that were in the comms section before they
// moved to the trap section, with their keys there. trap-enabled-by-default is handled
// separately: it becomes the trap's default state.
var legacyCommsTrapKeys = map[string]string{
	"trap-species":     "target-species",
	"protect-species":  "protect-species",
	"trap-duration":    "trap-duration",
	"protect-duration": "protect-duration",
}

// CommsOutAtESL is the comms output that sends the comms section's target species.
const CommsOutAtESL = "at-esl"

// CommsOutTrapControl is the comms output that controls a trap, which Sidekick calls "uart".
const (
	CommsOutTrapControl = "trap-control"
	CommsOutLegacyUART  = "uart"
)

// CommsOutSimple is the comms output that drives GPIO14 (the UART's TX pin) high while a trap
// should be active and low otherwise, e.g. for a relay. It uses the trap section's rules, but
// doesn't talk to a trap.
const CommsOutSimple = "simple"

// CommsOutJSONOut is the comms output that writes a JSON line to the UART for each classified
// track, for third party devices. It doesn't use the trap section.
const CommsOutJSONOut = "json-out"

// NormaliseCommsOut is the comms output by its current name: "uart", what Sidekick writes
// for trap control, is "trap-control".
func NormaliseCommsOut(commsOut string) string {
	if commsOut == CommsOutLegacyUART {
		return CommsOutTrapControl
	}
	return commsOut
}

// MigrateLegacyComms moves the trap settings an older config file has in the comms
// section: to the trap section, or to the comms section's target-species if the output is
// at-esl. Settings already in the trap section win. It writes the config anything changed
// anything, and reports whether it did.
func (c *Config) MigrateLegacyComms() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.update(); err != nil {
		return false, err
	}
	comms := copyAndInsensitiviseMap(c.v.GetStringMap(CommsKey))
	trap := copyAndInsensitiviseMap(c.v.GetStringMap(TrapKey))
	if !MoveLegacyCommsSettings(comms, trap) {
		return false, nil
	}
	// Setting a section only replaces the keys it has, so take the moved ones out.
	for legacyKey := range legacyCommsTrapKeys {
		if err := c.unset(CommsKey + "." + legacyKey); err != nil {
			return false, err
		}
	}
	if err := c.unset(CommsKey + ".trap-enabled-by-default"); err != nil {
		return false, err
	}
	for key, section := range map[string]map[string]any{CommsKey: comms, TrapKey: trap} {
		// The updated time is set when the section is.
		delete(section, "updated")
		if err := c.validateAndSet(key, section); err != nil {
			return false, fmt.Errorf("migrating the legacy comms settings, %s: %v", key, err)
		}
	}
	if c.AutoWrite {
		if err := c.write(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// MoveLegacyCommsSettings renames a comms-out of uart to trap-control, and moves the trap
// settings in comms to trap, or for trap-species
// to comms' target-species when the output is at-esl, and reports whether it moved any.
// Settings already in trap (or target-species in comms) win over the moved ones.
func MoveLegacyCommsSettings(comms, trap map[string]any) bool {
	changed := false
	if commsOut, ok := comms["comms-out"].(string); ok && NormaliseCommsOut(commsOut) != commsOut {
		comms["comms-out"] = NormaliseCommsOut(commsOut)
		changed = true
	}
	atESL := comms["comms-out"] == CommsOutAtESL
	for commsKey, trapKey := range legacyCommsTrapKeys {
		value, ok := comms[commsKey]
		if !ok {
			continue
		}
		delete(comms, commsKey)
		changed = true
		if value == nil {
			// Sidekick sends no species as null.
			if trapKey != "target-species" && trapKey != "protect-species" {
				continue
			}
			value = map[string]any{}
		}
		dest, key := trap, trapKey
		if commsKey == "trap-species" && atESL {
			dest, key = comms, "target-species"
		}
		if _, ok := dest[key]; !ok {
			dest[key] = value
		}
	}
	if value, ok := comms["trap-enabled-by-default"]; ok {
		delete(comms, "trap-enabled-by-default")
		changed = true
		if enabled, ok := value.(bool); ok {
			if _, ok := trap["default-state"]; !ok {
				trap["default-state"] = TrapSafe
				if enabled {
					trap["default-state"] = TrapArmed
				}
			}
		}
	}
	return changed
}

// PostProcessingComms are the comms outputs that need thermal-motion to run the classifier
// and postprocess tracks.
var PostProcessingComms = []string{"at-esl"}

// LowPowerComms are the comms outputs that work in low power mode, any other needs medium or
// high power.
var LowPowerComms = []string{"at-esl"}

// ThermalMotionForComms returns the thermal-motion run-classifier and postprocess settings
// needed to support comms with the given output.
// If comms is disabled, neither is needed. If it is enabled, run-classifier is always needed,
// and postprocess is needed only when commsOut is in PostProcessingComms.
func ThermalMotionForComms(enable bool, commsOut string) (runClassifier, postProcess bool) {
	if !enable {
		return false, false
	}
	return true, slices.Contains(PostProcessingComms, commsOut)
}

// NeedsMediumPower returns true if comms is enabled with an output that doesn't work in
// low power mode (see LowPowerComms), so the device must run in medium or high power mode.
func NeedsMediumPower(enable bool, commsOut string) bool {
	return enable && !slices.Contains(LowPowerComms, commsOut)
}
