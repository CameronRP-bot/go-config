/*
cacophony-config-sync - sync device settings with Cacophony Project API.
Copyright (C) 2018, The Cacophony Project

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/
package cacophonyconfigsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	api "github.com/TheCacophonyProject/go-api"
	config "github.com/TheCacophonyProject/go-config"
	"github.com/TheCacophonyProject/go-utils/logging"
	"github.com/TheCacophonyProject/modemd/connrequester"
	"github.com/TheCacophonyProject/modemd/modemlistener"
	"github.com/alexflint/go-arg"
	"github.com/rjeczalik/notify"
)

const (
	configDir              = config.DefaultConfigDir
	syncInterval           = time.Hour * 24
	apiErrorRetryInterval  = time.Minute      // How often to retry to connect to the API when it fails
	syncErrorRetryInterval = time.Minute * 10 // How often to retry when the config sync fails
)

func stringToTimeConverter(value any) (any, error) {
	strVal, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("expected string for time conversion, got %T", value)
	}
	parsedTime, err := time.Parse(time.RFC3339, strVal)
	if err != nil {
		return nil, fmt.Errorf("failed to parse time: %v", err)
	}
	return parsedTime, nil
}

// ConverterFunc defines the function signature for value conversion
type ConverterFunc func(any) (any, error)

// Mapping holds the API key, config key, and optional converter function
type Mapping struct {
	APIKey    string
	ConfigKey string
	MapKey    string
	Converter ConverterFunc
	// Validate checks a value from the API before it is written to the config,
	// for checks that the config's own validation doesn't make.
	Validate func(any) error
}

// Section holds the section name and its mappings
type Section struct {
	Name string
	Key  string
	// Config is a pointer to the section's struct, giving its type.
	Config   any
	Updated  time.Time
	Mappings []Mapping
	// FromAPI, if set, adjusts the section's settings from the API, keyed by
	// MapKey, before they are written to the config.
	FromAPI func(settings map[string]any)
	// ToAPI, if set, adjusts the section's settings for the API, keyed by
	// APIKey, given the section's config struct.
	ToAPI func(config any, settings map[string]any)
}

// wholeNumberIn validates that a value is a whole number from min to max, since
// the config would otherwise truncate or wrap it to fit an integer field.
func wholeNumberIn(min, max float64) func(any) error {
	return func(value any) error {
		var f float64
		v := reflect.ValueOf(value)
		switch {
		case v.CanInt():
			f = float64(v.Int())
		case v.CanUint():
			f = float64(v.Uint())
		case v.CanFloat():
			f = v.Float()
		default:
			return fmt.Errorf("expected a number, got %T", value)
		}
		if f != math.Trunc(f) || f < min || f > max {
			return fmt.Errorf("expected a whole number from %v to %v, got %v", min, max, value)
		}
		return nil
	}
}

// batteryFromAPI completes battery settings from the API. The web portal leaves
// out the chemistry or cell count to have the device detect it, so that they
// are cleared rather than left as they were, and sets the battery as manually
// configured when either is given, as managementd does.
func batteryFromAPI(settings map[string]any) {
	if _, ok := settings["chemistry"]; !ok {
		settings["chemistry"] = ""
	}
	if _, ok := settings["manual-cell-count"]; !ok {
		settings["manual-cell-count"] = 0
	}
	settings["manually-configured"] = !isEmptyValue(settings["chemistry"]) ||
		!isEmptyValue(settings["manual-cell-count"])
}

// batteryToAPI only reports the chemistry and cell count when the battery is
// manually configured, since otherwise the device detects them.
func batteryToAPI(conf any, settings map[string]any) {
	if !conf.(*config.Battery).IsManuallyConfigured() {
		settings["chemistry"] = ""
		settings["manualCellCount"] = 0
	}
}

// oneOf validates that a value is one of the given strings.
func oneOf(values ...string) func(any) error {
	return func(value any) error {
		s, ok := value.(string)
		if !ok || !slices.Contains(values, s) {
			return fmt.Errorf("expected one of %q, got %v", values, value)
		}
		return nil
	}
}

// durationString validates a duration the API gives as a string like "30s".
func durationString(value any) error {
	s, ok := value.(string)
	if !ok {
		return fmt.Errorf("expected a duration string, got %T", value)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if d < 0 {
		return fmt.Errorf("duration can't be negative")
	}
	return nil
}

// speciesConfidences validates species with the confidence needed for each, as
// the API gives them, a map of species names to whole numbers from 0 to 100.
func speciesConfidences(value any) error {
	species, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("expected a map of species to confidences, got %T", value)
	}
	validConfidence := wholeNumberIn(0, 100)
	for animal, confidence := range species {
		if err := validConfidence(confidence); err != nil {
			return fmt.Errorf("confidence for %s: %w", animal, err)
		}
	}
	return nil
}

// trapFromAPI clears the species lists the API leaves out, since the API
// replaces the whole trap section when it is changed.
func trapFromAPI(settings map[string]any) {
	for _, key := range []string{"target-species", "protect-species"} {
		if _, ok := settings[key]; !ok {
			settings[key] = map[string]any{}
		}
	}
}

// trapToAPI always reports the default state and both species lists, as the API
// requires them. The lists are made non-nil so that they aren't left out as empty
// when uploaded.
func trapToAPI(conf any, settings map[string]any) {
	trap := conf.(*config.Trap)
	if trap.DefaultState == "" {
		settings["defaultState"] = config.TrapArmed
	}
	for apiKey, species := range map[string]map[string]int32{
		"target":  trap.TargetSpecies,
		"protect": trap.ProtectSpecies,
	} {
		if species == nil {
			species = map[string]int32{}
		}
		settings[apiKey] = species
	}
}

// commsModes are the comms outputs as the API names them.
var commsModes = []string{config.CommsOutTrapControl, config.CommsOutSimple, config.CommsOutJSONOut, config.CommsOutAtESL}

// commsFromAPI clears the species list the API leaves out, since the API replaces the whole
// comms section when it is changed.
func commsFromAPI(settings map[string]any) {
	if _, ok := settings["target-species"]; !ok {
		settings["target-species"] = map[string]any{}
	}
}

// commsToAPI adjusts the comms settings for the API:
//   - mode is "trap-control" if the config still uses its old name, "uart".
//   - target is never nil, so an empty species list isn't omitted.
//   - powerUpDuration is a string, like "10s".
func commsToAPI(conf any, settings map[string]any) {
	comms := conf.(*config.Comms)
	if mode := config.NormaliseCommsOut(comms.CommsOut); mode != comms.CommsOut {
		settings["mode"] = mode
	}
	species := comms.TargetSpecies
	if species == nil {
		species = map[string]int32{}
	}
	settings["target"] = species
	settings["powerUpDuration"] = comms.PowerUpDuration.String()
}

// Sections is a slice of Section
type Sections []Section

// IMPORTANT: apikey refers to the field from the api, config key is the map structure name, and map key is the mapped key to the config
var ConfigSections = Sections{
	{
		Name:   "thermalRecording",
		Key:    config.ThermalRecorderKey,
		Config: &config.ThermalRecorder{},
		Mappings: []Mapping{
			{
				APIKey:    "useLowPowerMode",
				ConfigKey: "UseLowPowerMode",
				MapKey:    "use-low-power-mode",
			},
			{
				APIKey:    "instantClassify",
				ConfigKey: "InstantClassify",
				MapKey:    "instant-classify",
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter, // Use the converter here
			},
		},
	},
	{
		Name:   "audioRecording",
		Key:    config.AudioRecordingKey,
		Config: &config.AudioRecording{},
		Mappings: []Mapping{
			{
				APIKey:    "audioMode",
				ConfigKey: "AudioMode",
				MapKey:    "audio-mode",
			},
			{
				APIKey:    "audioSeed",
				ConfigKey: "AudioSeed",
				MapKey:    "random-seed",
				Validate:  wholeNumberIn(0, math.MaxUint32),
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter,
			},
		},
	},
	{
		Name:   "windows",
		Key:    config.WindowsKey,
		Config: &config.Windows{},
		Mappings: []Mapping{
			{
				APIKey:    "startRecording",
				ConfigKey: "StartRecording",
				MapKey:    "start-recording",
			},
			{
				APIKey:    "stopRecording",
				ConfigKey: "StopRecording",
				MapKey:    "stop-recording",
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter,
			},
		},
	},
	{
		Name:   "location",
		Key:    config.LocationKey,
		Config: &config.Location{},
		Mappings: []Mapping{
			{
				APIKey:    "lat",
				ConfigKey: "Latitude",
				MapKey:    "latitude",
			},
			{
				APIKey:    "lng",
				ConfigKey: "Longitude",
				MapKey:    "longitude",
			},
		},
	},
	{
		Name:   "battery",
		Key:    config.BatteryKey,
		Config: &config.Battery{},
		Mappings: []Mapping{
			{
				APIKey:    "chemistry",
				ConfigKey: "Chemistry",
				MapKey:    "chemistry",
			},
			{
				APIKey:    "manualCellCount",
				ConfigKey: "ManualCellCount",
				MapKey:    "manual-cell-count",
				Validate:  wholeNumberIn(0, math.MaxInt32),
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter,
			},
		},
		FromAPI: batteryFromAPI,
		ToAPI:   batteryToAPI,
	},
	{
		Name:   "comms",
		Key:    config.CommsKey,
		Config: &config.Comms{},
		Mappings: []Mapping{
			{
				APIKey:    "enabled",
				ConfigKey: "Enable",
				MapKey:    "enable",
			},
			{
				APIKey:    "mode",
				ConfigKey: "CommsOut",
				MapKey:    "comms-out",
				Validate:  oneOf(commsModes...),
			},
			{
				APIKey:    "target",
				ConfigKey: "TargetSpecies",
				MapKey:    "target-species",
				Validate:  speciesConfidences,
			},
			{
				APIKey:    "bluetooth",
				ConfigKey: "Bluetooth",
				MapKey:    "bluetooth",
			},
			{
				APIKey:    "powerOutput",
				ConfigKey: "PowerOutput",
				MapKey:    "power-output",
				Validate:  oneOf("on", "off", "comms-only"),
			},
			{
				APIKey:    "powerUpDuration",
				ConfigKey: "PowerUpDuration",
				MapKey:    "power-up-duration",
				Validate:  durationString,
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter,
			},
		},
		FromAPI: commsFromAPI,
		ToAPI:   commsToAPI,
	},
	{
		Name:   "trap",
		Key:    config.TrapKey,
		Config: &config.Trap{},
		Mappings: []Mapping{
			{
				APIKey:    "defaultState",
				ConfigKey: "DefaultState",
				MapKey:    "default-state",
				Validate:  oneOf(config.TrapArmed, config.TrapSafe),
			},
			{
				APIKey:    "target",
				ConfigKey: "TargetSpecies",
				MapKey:    "target-species",
				Validate:  speciesConfidences,
			},
			{
				APIKey:    "protect",
				ConfigKey: "ProtectSpecies",
				MapKey:    "protect-species",
				Validate:  speciesConfidences,
			},
			{
				APIKey:    "updated",
				ConfigKey: "Updated",
				MapKey:    "updated",
				Converter: stringToTimeConverter,
			},
		},
		FromAPI: trapFromAPI,
		ToAPI:   trapToAPI,
	},
}

type CacophonyAPIInterface interface {
	DeviceID() int
	GetDeviceSettings() (map[string]any, error)
	UpdateDeviceSettings(settings map[string]any) (map[string]any, error)
}

type CacophonyConfigInterface interface {
	Unmarshal(key string, rawVal any) error
	SetFromMap(sectionKey string, newConfig map[string]any, force bool) error
	Write() error
}

type SyncService struct {
	apiClient CacophonyAPIInterface
	config    *config.Config
}

// errNoConnection is used to report that an internet connection could not be
// made, so that it can be told apart from other errors.
var errNoConnection = errors.New("no internet connection")

// isNetworkError returns true if the error was caused by the internet
// connection, such as there being no connection, a DNS failure, or a timeout.
// These are expected to happen from time to time so they are retried, other
// errors are returned so that they are not hidden.
func isNetworkError(err error) bool {
	if errors.Is(err, errNoConnection) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// connectToAPI will keep trying to make an API client while it is failing
// because of the internet connection, so that a temporary internet issue
// doesn't stop the service from starting.
func connectToAPI() (CacophonyAPIInterface, error) {
	for {
		apiClient, err := newAPIClient()
		if err == nil {
			return apiClient, nil
		}
		if !isNetworkError(err) {
			return nil, err
		}
		log.Warnf("Failed to create API client because of a network issue, trying again in %v: %v", apiErrorRetryInterval, err)
		time.Sleep(apiErrorRetryInterval)
	}
}

// newAPIClient authenticates with the API as the device in the config file.
var newAPIClient = func() (CacophonyAPIInterface, error) {
	return api.New()
}

// checkDeviceID makes a new API client if the device in the config file is not
// the one the current client is for. Reregistering the device, as Sidekick does
// when moving it to another group, gives it a new id and password, and the old
// client would carry on syncing settings with the old device.
func (s *SyncService) checkDeviceID() error {
	var device config.Device
	if err := s.config.Unmarshal(config.DeviceKey, &device); err != nil {
		return err
	}
	if device.ID == s.apiClient.DeviceID() {
		return nil
	}
	log.Infof("Device id changed from %d to %d, authenticating as the new device", s.apiClient.DeviceID(), device.ID)
	apiClient, err := newAPIClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}
	s.apiClient = apiClient
	return nil
}

func NewSyncService() (*SyncService, error) {
	// Wait for an internet connection.
	cr := connrequester.NewConnectionRequester()
	log.Info("Requesting internet connection")
	cr.Start()
	err := cr.WaitUntilUpLoop(2*time.Minute, time.Hour, -1)
	if err != nil {
		return nil, err
	}
	log.Println("Internet connection made")
	defer cr.Stop()
	apiClient, err := connectToAPI()
	if err != nil {
		return nil, fmt.Errorf("failed to create API client: %v", err)
	}

	conf, err := config.New(configDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create config handler: %v", err)
	}

	return &SyncService{
		apiClient: apiClient,
		config:    conf,
	}, nil
}

func (s *SyncService) PrintConfig() {
	content, err := os.ReadFile(filepath.Join(configDir, config.ConfigFileName))
	if err != nil {
		log.Errorf("Error reading config file: %v", err)
		return
	}

	inSecretsSection := false
	var out strings.Builder
	for line := range strings.SplitSeq(string(content), "\n") {
		// Just some white space.
		if strings.TrimSpace(line) == "" {
			out.WriteString(line)
			out.WriteString("\n")
			continue
		}
		// Detect when the secrets section starts [secrets].
		if strings.HasPrefix(line, "[secrets]") {
			inSecretsSection = true
			out.WriteString(line)
			out.WriteString("\n")
			continue
		}
		// Detect when secrets section ends.
		if strings.HasPrefix(line, "[") {
			inSecretsSection = false
		}
		if inSecretsSection {
			parts := strings.Split(line, "=")
			if len(parts) >= 2 {
				out.WriteString(fmt.Sprintf("%s = ************\n", parts[0]))
			} else {
				log.Warn("Not too sure how to parse line in secrets section")
			}
		} else {
			out.WriteString(line)
			out.WriteString("\n")
		}
	}

	log.Info("Current Config:\n" + out.String())
}

func (s *SyncService) syncSettings() error {
	// Wait for an internet connection.
	cr := connrequester.NewConnectionRequester()
	log.Info("Requesting internet connection")
	cr.Start()
	if err := cr.WaitUntilUpLoop(2*time.Minute, time.Minute, 0); err != nil {
		return errNoConnection
	}
	log.Println("Internet connection made")
	defer cr.Stop()
	return s.sync()
}

// sync sends the device's settings to the API, then updates the config with
// any that are newer on the API.
func (s *SyncService) sync() error {
	deviceSettings, err := s.readCurrentSettings()
	if err != nil {
		return fmt.Errorf("failed to read current settings: %v", err)
	}
	// readCurrentSettings has reloaded the config file.
	if err := s.checkDeviceID(); err != nil {
		return err
	}
	log.Printf("Device Settings: %+v", deviceSettings)

	// Send config to server and get the updated settings
	serverSettings, err := s.uploadSettingsToAPI(deviceSettings)
	if err != nil {
		return fmt.Errorf("failed to upload settings to API: %w", err)
	}

	// Map server settings to expected config structure
	mappedSettings := s.mapServerSettingsToConfig(serverSettings)
	// Filter out unchanged settings
	filteredSettings := s.filterUnchangedSettings(mappedSettings, deviceSettings)

	if len(filteredSettings) == 0 {
		log.Println("No settings to update after filtering")
		return nil
	}

	if err := s.updateConfig(filteredSettings); err != nil {
		return fmt.Errorf("failed to update config: %v", err)
	}

	return nil
}

func (s *SyncService) filterUnchangedSettings(mappedSettings, deviceSettings map[string]any) map[string]any {
	filteredSettings := make(map[string]any)

	log.Println("Starting to filter unchanged settings")

	for _, section := range ConfigSections {
		log.Printf("Checking section: %s", section.Key)

		if mappedSectionSettings, ok := mappedSettings[section.Key]; ok {
			mappedSection := mappedSectionSettings.(map[string]any)
			deviceSection, deviceOk := deviceSettings[section.Name].(map[string]any)

			if !deviceOk {
				log.Printf("Warning: Device settings for section %s not found or not a map", section.Name)
				filteredSettings[section.Key] = mappedSection
				continue
			}

			// Taking the same settings again would only write the config again,
			// restarting the services that use it. This happens as times are kept
			// to different precisions: older software writes the config's to the
			// second, though the device can upload them to the nanosecond, and the
			// web portal to the millisecond, so the API's can look newer.
			if sameSettings(section, mappedSection, deviceSection) {
				log.Printf("Filtering out section %s: the device has the same settings", section.Key)
				continue
			}

			// Find the "updated" field for this section
			var updatedField string
			for _, mapping := range section.Mappings {
				if mapping.APIKey == "updated" {
					updatedField = mapping.MapKey
					break
				}
			}

			if updatedField != "" {
				mappedUpdateTime, mappedOk := mappedSection[updatedField].(time.Time)
				deviceUpdateTime, deviceOk := deviceSection["updated"].(time.Time)

				if mappedOk && deviceOk {
					log.Printf("Section %s - Mapped update time: %v, Device update time: %v",
						section.Key, mappedUpdateTime, deviceUpdateTime)

					// If the mapped update time is after the device update time, include this section
					if mappedUpdateTime.After(deviceUpdateTime) {
						log.Printf("Including section %s: mapped time is newer", section.Key)
						filteredSettings[section.Key] = mappedSection
					} else {
						log.Printf("Filtering out section %s: mapped time is not newer", section.Key)
					}
				} else {
					log.Printf("Warning: Couldn't compare update times for section %s. Including it to be safe.", section.Key)
					filteredSettings[section.Key] = mappedSection
				}
			} else {
				log.Printf("No 'updated' field found for section %s. Including it.", section.Key)
				filteredSettings[section.Key] = mappedSection
			}
		} else {
			log.Printf("Section %s not found in mapped settings", section.Key)
		}
	}

	log.Printf("Filtered settings: %+v", filteredSettings)
	return filteredSettings
}

// sameSettings reports whether the settings from the API, keyed by MapKey, are the
// ones the device has, keyed by APIKey. Only the settings the API gives are compared,
// as JSON, since they have different types on each side.
func sameSettings(section Section, apiSettings, deviceSettings map[string]any) bool {
	for _, mapping := range section.Mappings {
		if mapping.APIKey == "updated" {
			continue
		}
		apiValue, ok := apiSettings[mapping.MapKey]
		if !ok {
			continue
		}
		apiJSON, apiErr := json.Marshal(apiValue)
		deviceJSON, deviceErr := json.Marshal(deviceSettings[mapping.APIKey])
		if apiErr != nil || deviceErr != nil || !bytes.Equal(apiJSON, deviceJSON) {
			return false
		}
	}
	return true
}

func (s *SyncService) readCurrentSettings() (map[string]any, error) {
	if err := s.config.Reload(); err != nil {
		return nil, err
	}
	settings := make(map[string]any)

	for _, section := range ConfigSections {
		// A new struct each time, as unmarshalling leaves fields that aren't in
		// the config as they were.
		sectionConfig := reflect.New(reflect.TypeOf(section.Config).Elem()).Interface()
		err := s.config.Unmarshal(section.Key, sectionConfig)
		if err != nil {
			return nil, err
		}

		sectionData := reflect.ValueOf(sectionConfig).Elem()

		sectionSettings := make(map[string]any)
		for _, mapping := range section.Mappings {
			field := sectionData.FieldByName(mapping.ConfigKey)
			if field.IsValid() {
				sectionSettings[mapping.APIKey] = field.Interface()
			} else {
				log.Warnf("Field %s not found in section %s\n", mapping.ConfigKey, section.Key)
			}
		}
		if section.ToAPI != nil {
			section.ToAPI(sectionConfig, sectionSettings)
		}

		settings[section.Name] = sectionSettings
	}

	return settings, nil
}

func (s *SyncService) mapServerSettingsToConfig(serverSettings map[string]any) map[string]any {
	mappedSettings := make(map[string]any)

	// Check if serverSettings is nil
	if serverSettings == nil {
		log.Println("Server settings are nil, returning empty mapped settings")
		return mappedSettings
	}

	for _, section := range ConfigSections {
		sectionSettings := make(map[string]any)

		// Check if the section exists in serverSettings
		if sectionData, ok := serverSettings[section.Name]; ok {
			// Check if sectionData is a map[string]any
			if sectionMap, ok := sectionData.(map[string]any); ok {
				for _, mapping := range section.Mappings {
					if value, ok := sectionMap[mapping.APIKey]; ok {
						// If this is the "updated" field, convert it to time.Time
						if mapping.APIKey == "updated" {
							if timeStr, ok := value.(string); ok {
								parsedTime, err := time.Parse(time.RFC3339Nano, timeStr)
								if err != nil {
									log.Printf("Error parsing time for %s in section %s: %v", mapping.APIKey, section.Name, err)
									sectionSettings[mapping.MapKey] = value
								} else {
									sectionSettings[mapping.MapKey] = parsedTime
									log.Printf("Converted time for %s in section %s: %v", mapping.APIKey, section.Name, parsedTime)
								}
							} else {
								log.Printf("Expected string for %s in section %s, got %T", mapping.APIKey, section.Name, value)
								sectionSettings[mapping.MapKey] = value
							}
						} else {
							sectionSettings[mapping.MapKey] = value
						}
						if mapping.Validate != nil {
							if err := mapping.Validate(value); err != nil {
								log.Errorf("Ignoring section %s from the API, invalid %s: %v", section.Name, mapping.APIKey, err)
								sectionSettings = nil
								break
							}
						}
					}
				}
			}
		}

		// Only add non-empty sections
		if len(sectionSettings) > 0 {
			if section.FromAPI != nil {
				section.FromAPI(sectionSettings)
			}
			mappedSettings[section.Key] = sectionSettings
		}
	}

	log.Printf("Final mapped settings: %+v", mappedSettings)
	return mappedSettings
}

func (s *SyncService) updateConfig(settings map[string]any) error {
	fmt.Printf("Settings: %v\n", settings)
	// Write the config once, at the end, as services restart or reload on each
	// change to it.
	s.config.AutoWrite = false
	defer func() { s.config.AutoWrite = true }()
	for _, section := range ConfigSections {
		if sectionSettings, ok := settings[section.Key]; ok {
			newConfig := sectionSettings.(map[string]any)
			fmt.Printf("New config: %v\n", newConfig)
			// Invalid settings from the API are left out, keeping the device's,
			// so that they don't stop the other sections or later syncs.
			err := s.config.SetFromMap(section.Key, newConfig, false)
			if err != nil {
				log.Errorf("Ignoring section %s from the API, failed to set it: %v", section.Name, err)
			}
		}
	}

	if _, ok := settings[config.CommsKey]; ok {
		s.applyCommsRules()
	}

	if err := s.config.Write(); err != nil {
		return fmt.Errorf("failed to write config: %v", err)
	}
	return nil
}

// applyCommsRules updates the other sections that the comms settings depend on, as managementd
// does when comms is changed there:
//   - thermal-motion's run-classifier and postprocess are set to what the comms output needs.
//   - If the output doesn't work in low power mode and the camera is set to low power mode,
//     thermal-recorder's instant-classify is turned on, which puts thermal-recorder in medium
//     power mode.
//
// It only changes the in-memory config; the caller writes it.
func (s *SyncService) applyCommsRules() {
	comms := config.DefaultComms()
	if err := s.config.Unmarshal(config.CommsKey, &comms); err != nil {
		log.Errorf("Failed to read comms to apply its rules: %v", err)
		return
	}
	runClassifier, postProcess := config.ThermalMotionForComms(comms.Enable, comms.CommsOut)
	log.Infof("Comms enabled %v, output %q: setting thermal-motion run-classifier %v, postprocess %v", comms.Enable, comms.CommsOut, runClassifier, postProcess)
	err := s.config.SetFromMap(config.ThermalMotionKey, map[string]any{"run-classifier": runClassifier, "postprocess": postProcess}, false)
	if err != nil {
		log.Errorf("Failed to set thermal-motion for comms: %v", err)
	}

	if !config.NeedsMediumPower(comms.Enable, comms.CommsOut) {
		return
	}
	recorder := config.DefaultThermalRecorder()
	if err := s.config.Unmarshal(config.ThermalRecorderKey, &recorder); err != nil {
		log.Errorf("Failed to read thermal-recorder to apply comms rules: %v", err)
		return
	}
	if !recorder.UseLowPowerMode || recorder.InstantClassify {
		return
	}
	log.Info("Comms needs medium power: switching thermal-recorder from low power to medium power mode")
	if err := s.config.SetFromMap(config.ThermalRecorderKey, map[string]any{"instant-classify": true}, false); err != nil {
		log.Errorf("Failed to set thermal-recorder for comms: %v", err)
	}
}

func (s *SyncService) uploadSettingsToAPI(settings map[string]any) (map[string]any, error) {
	settingsMap := make(map[string]any)

	for _, section := range ConfigSections {
		sectionMap := make(map[string]any)
		if date, ok := settings[section.Name].(map[string]any)["updated"]; ok && !isEmptyValue(date) {
			for _, mapping := range section.Mappings {
				if value, ok := settings[section.Name].(map[string]any)[mapping.APIKey]; ok {
					// Check if the value is non-empty before adding it to the map
					if !isEmptyValue(value) {
						log.Printf("Adding value to settings: %v", value)
						sectionMap[mapping.APIKey] = value
					}
				}
			}
		}
		if len(sectionMap) > 0 {
			settingsMap[section.Name] = sectionMap
		}
	}

	updatedSettings, err := s.apiClient.UpdateDeviceSettings(settingsMap)
	if err != nil {
		return nil, fmt.Errorf("failed to update settings on API: %w", err)
	}
	log.Printf("Update Settings: %+v", updatedSettings)
	return updatedSettings, nil
}

// isEmptyValue checks if a value is considered empty: nil, a zero time, number
// or string, or an empty slice or map. Booleans are never empty, so false is sent.
func isEmptyValue(v any) bool {
	switch value := v.(type) {
	case nil:
		return true
	case bool:
		return false
	case []any:
		return len(value) == 0
	case map[string]any:
		return len(value) == 0
	default:
		return reflect.ValueOf(v).IsZero()
	}
}

var (
	log     = logging.NewLogger("info")
	version = "<not set>"
)

type Args struct {
	SyncDelay time.Duration `arg:"--sync-delay" default:"10s" help:"how long to wait after the config file changes before syncing, restarting if it changes again"`
	logging.LogArgs
}

var defaultArgs = Args{}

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

	log.Println("Starting Cacophony Config Sync Service")

	log.Info("Running version: ", version)

	// Making runSyncChannel, string returned is the reason for the sync.
	runSyncChannel := makeSyncChannel(args.SyncDelay)

	syncService, err := NewSyncService()
	if err != nil {
		return fmt.Errorf("failed to initialize sync service: %v", err)
	}

	modemSyncInterval := time.Minute * 30
	lastSyncTime := time.Time{}

	// How long to wait for the next interval sync. This is shortened when a
	// sync fails so that it is retried sooner.
	syncWait := syncInterval

	for {
		var syncReason string
		select {
		case syncReason = <-runSyncChannel:
		case <-time.After(syncWait):
			syncReason = "interval sync"
		}
		syncWait = syncInterval

		if syncReason == "modem connected" && time.Since(lastSyncTime) < modemSyncInterval {
			log.Infof("Skipping sync from modem connect as sync was ran within %s", modemSyncInterval.String())
			continue
		}

		// TODO: If a sync occurs, and the file is changed. This will trigger another sync after the 10 second wait.
		//       This is just a minor issue at the moment and can be fixed later.
		//       Could compare the last config from the API and the local config, if they are the same, then don't sync again

		log.Info("Running sync for reason: ", syncReason)
		log.Println("Config before sync:")
		syncService.PrintConfig()
		// Perform a single sync operation
		if err := syncService.syncSettings(); err != nil {
			if !isNetworkError(err) {
				return fmt.Errorf("sync operation failed: %v", err)
			}
			// A sync can fail because of the internet connection, so
			// just log it and try again sooner instead of exiting.
			log.Warnf("Sync failed because of a network issue, trying again in %v: %v", syncErrorRetryInterval, err)
			syncWait = syncErrorRetryInterval
			continue
		}
		log.Println("Config after sync:")
		syncService.PrintConfig()
		lastSyncTime = time.Now()
	}
}

func makeSyncChannel(syncDelay time.Duration) chan string {
	// Make channel that will trigger a sync, the string is the reason for the sync.
	c := make(chan string, 10)

	// Add initial sync
	c <- "initial sync"

	// Setup modem connected signals to channel
	go func(c chan string) {
		failedCount := 0
		var modemConnectedChan chan time.Time
		for {
			var err error
			modemConnectedChan, err = modemlistener.GetModemConnectedSignalListener()
			if err != nil {
				// Will probably just be a system timing issue, try again in a second
				time.Sleep(time.Second)
				failedCount++
				if failedCount == 10 { // Just log this once
					log.Error("Failed to get modem connected signal listener")
				}
			} else {
				// Got the signal listener, break out of the loop
				break
			}
		}

		for {
			<-modemConnectedChan
			c <- "modem connected"
		}
	}(c)

	// Setup config file changes to channel
	go func(c chan string) {
		configFilePath := filepath.Join(configDir, config.ConfigFileName)
		fsEvents := make(chan notify.EventInfo, 16)
		if err := notify.Watch(configFilePath, fsEvents,
			notify.Write,
			notify.Create,
			notify.Rename,
			notify.Remove,
		); err != nil {
			log.Error("watch:", err)
			return
		}
		defer notify.Stop(fsEvents)

		fileChange := false
		for {
			// This select with the timeout is used so if the config file is changed, it will wait
			// syncDelay before triggering the sync, and any more config changes will restart the timer.
			// This is so you won't get lots of sync calls when someone is on sidekick and changing the config lots
			select {
			case <-fsEvents:
				fileChange = true
				log.Infof("Config file changes, waiting %v until triggering sync.", syncDelay)
			case <-time.After(syncDelay):
				if fileChange {
					log.Info("Triggering sync from config change.")
					c <- "config file changed"
					fileChange = false
				}
			}
		}
	}(c)

	return c
}
