package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"
)

const TrapKey = "trap"

// Trap default states.
const (
	// TrapArmed has the trap trigger on any movement, unless a species to protect has
	// been seen recently.
	TrapArmed = "armed"
	// TrapSafe has the trap trigger only while a species to trap has been seen
	// recently, and no species to protect.
	TrapSafe = "safe"
)

func init() {
	allSections[TrapKey] = section{
		key:         TrapKey,
		mapToStruct: trapMapToStruct,
		validate:    trapValidateFunc,
		defaultValue: func() any {
			return DefaultTrap()
		},
		pointerValue: func() any {
			return &Trap{}
		},
	}
}

// Trap is how comms acts on classifications to control a trap, whichever output it uses.
type Trap struct {
	// DefaultState is TrapArmed or TrapSafe, with TrapArmed when it's empty.
	DefaultState string `mapstructure:"default-state"`
	// TargetSpecies are the species to trap, with the confidence needed for each.
	TargetSpecies map[string]int32 `mapstructure:"target-species"`
	// ProtectSpecies are the species that disable the trap, with the confidence needed for each.
	ProtectSpecies map[string]int32 `mapstructure:"protect-species"`
	// TrapDuration is how long to keep the trap enabled for after seeing a species to trap.
	TrapDuration time.Duration `mapstructure:"trap-duration"`
	// ProtectDuration is how long to keep the trap disabled for after seeing a species to protect.
	ProtectDuration time.Duration `mapstructure:"protect-duration"`
	// Config is sent to the trap as its config.json.
	Config  map[string]any `mapstructure:"config"`
	Updated any            `mapstructure:"updated,omitempty"`
}

func DefaultTrap() Trap {
	return Trap{
		DefaultState:    TrapArmed,
		TrapDuration:    time.Minute,
		ProtectDuration: time.Minute,
		Config:          map[string]any{},
	}
}

// EnabledByDefault is whether the trap is enabled when no species to trap or protect
// have been seen recently.
func (t Trap) EnabledByDefault() bool {
	return t.DefaultState != TrapSafe
}

func trapMapToStruct(m map[string]any) (any, error) {
	var s Trap
	if err := decodeStructFromMap(&s, m, jsonStringToMap); err != nil {
		return nil, err
	}
	return s, nil
}

// trapValidateFunc validates a trap section, which can be just the keys being set.
func trapValidateFunc(trap any) error {
	var t Trap
	var err error
	if m, ok := trap.(map[string]any); ok {
		// Decoded as the section is, so that durations can be strings like "1m", but
		// not with the config as a JSON string, which is only converted by SetFromMap.
		err = decodeStructFromMap(&t, m, nil)
	} else {
		t, err = ConvertToStruct[Trap](trap)
	}
	if err != nil {
		return err
	}
	if t.TrapDuration < 0 || t.ProtectDuration < 0 {
		return fmt.Errorf("durations can't be negative")
	}
	if t.DefaultState != "" && t.DefaultState != TrapArmed && t.DefaultState != TrapSafe {
		return fmt.Errorf("default state must be %q or %q, got %q", TrapArmed, TrapSafe, t.DefaultState)
	}
	for _, species := range []map[string]int32{t.TargetSpecies, t.ProtectSpecies} {
		for animal, confidence := range species {
			if animal == "" {
				return fmt.Errorf("species name can't be empty")
			}
			if confidence < 0 || confidence > 100 {
				return fmt.Errorf("confidence for %s must be from 0 to 100, got %d", animal, confidence)
			}
		}
	}
	for animal := range t.TargetSpecies {
		if _, ok := t.ProtectSpecies[animal]; ok {
			return fmt.Errorf("%s can't be both a species to trap and to protect", animal)
		}
	}
	return nil
}

func jsonStringToMap(f reflect.Type, t reflect.Type, data any) (any, error) {
	if f.Kind() != reflect.String || t != reflect.TypeFor[map[string]any]() {
		return data, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(data.(string)), &m); err != nil {
		return nil, fmt.Errorf("failed to parse JSON string as map: %v", err)
	}
	return m, nil
}
