// go-config - Library for reading cacophony config files.
// Copyright (C) 2026, The Cacophony Project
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
	"reflect"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"
)

func init() {
	allSections[RemoteAccessKey] = section{
		key:         RemoteAccessKey,
		mapToStruct: remoteAccessMapToStruct,
		validate:    noValidateFunc,
		defaultValue: func() any {
			return DefaultRemoteAccess()
		},
		pointerValue: func() any {
			return &RemoteAccess{}
		},
	}
	allSectionDecodeHookFuncs = append(allSectionDecodeHookFuncs, remoteAccessToMap)
}

const RemoteAccessKey = "remote-access"

// RemoteAccess controls whether the device can be reached remotely over the
// tailnet (Tailscale/Headscale). Remote access is on while the current time is
// before EnabledUntil, and off otherwise, so it turns itself off when that time
// passes. A zero EnabledUntil (the default) means off.
type RemoteAccess struct {
	EnabledUntil time.Time `mapstructure:"enabled-until"`
	Updated      time.Time `mapstructure:"updated"`
}

// DefaultRemoteAccess returns remote access turned off. Updated is left zero so
// the default never looks newer than a value that was set somewhere.
func DefaultRemoteAccess() RemoteAccess {
	return RemoteAccess{}
}

// Enabled reports whether remote access is on at time t.
func (r RemoteAccess) Enabled(t time.Time) bool {
	return t.Before(r.EnabledUntil)
}

// RemoteAccess reads the remote-access section. Unlike Unmarshal it also
// accepts enabled-until written as a string (quoted RFC 3339, or "" for off),
// which is easy to end up with when editing the file by hand. A missing
// section gives the default: off.
func (c *Config) RemoteAccess() (RemoteAccess, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw := c.get(RemoteAccessKey)
	if raw == nil {
		return DefaultRemoteAccess(), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return RemoteAccess{}, fmt.Errorf("%s is not a section", RemoteAccessKey)
	}
	s, err := remoteAccessMapToStruct(m)
	if err != nil {
		return RemoteAccess{}, err
	}
	return s.(RemoteAccess), nil
}

func remoteAccessMapToStruct(m map[string]any) (any, error) {
	var s RemoteAccess
	if err := decodeStructFromMap(&s, m, emptyStringToZeroTime); err != nil {
		return nil, err
	}
	return s, nil
}

// remoteAccessToMap keeps the time fields as times when the section is turned
// into a map for writing. Without it mapstructure turns each time.Time into an
// empty map, and enabled-until is lost.
func remoteAccessToMap(f reflect.Type, t reflect.Type, data any) (any, error) {
	if t != mapStrInterfaceType {
		return data, nil
	}
	switch f {
	case reflect.TypeFor[*RemoteAccess]():
		data = *(data.(*RemoteAccess)) // follow the pointer
		fallthrough
	case reflect.TypeFor[RemoteAccess]():
		ra := data.(RemoteAccess)
		m := map[string]any{}
		err := mapstructure.Decode(ra, &m)
		m["enabled-until"] = ra.EnabledUntil
		m["updated"] = ra.Updated
		return m, err
	default:
		return data, nil
	}
}

// emptyStringToZeroTime lets `enabled-until = ""` mean off, instead of failing
// to parse as a time.
func emptyStringToZeroTime(f reflect.Type, t reflect.Type, data any) (any, error) {
	if t != reflect.TypeFor[time.Time]() || f.Kind() != reflect.String {
		return data, nil
	}
	if strings.TrimSpace(data.(string)) == "" {
		return time.Time{}, nil
	}
	return data, nil
}
