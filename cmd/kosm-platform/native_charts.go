package main

import (
	"fmt"

	"github.com/BurntSushi/toml"
)

const (
	harborComponent    = "harbor"
	rancherComponent   = "rancher"
	rancherPublicEntry = "rancher-public-entry"
)

type harborSettings struct {
	Enabled  *bool          `toml:"enabled"`
	Settings map[string]any `toml:"settings"`
}

type rancherSettings struct {
	Enabled     *bool          `toml:"enabled"`
	Settings    map[string]any `toml:"settings"`
	PublicEntry map[string]any `toml:"public_entry"`
}

func isNativeChartSetting(key toml.Key) bool {
	const chartSettingDepth = 2

	if len(key) < chartSettingDepth {
		return false
	}

	switch key[0] {
	case harborComponent:
		return key[1] == "settings"
	case rancherComponent:
		return key[1] == "settings" || key[1] == "public_entry"
	default:
		return false
	}
}

func (s *stack) decodeNativeChart(
	metadata *toml.MetaData,
	name string,
	table toml.Primitive,
) error {
	if name == harborComponent {
		var config harborSettings

		err := metadata.PrimitiveDecode(table, &config)
		if err != nil {
			return fmt.Errorf("decode Harbor: %w", err)
		}

		if config.Enabled == nil || *config.Enabled {
			s.appendNativeChart(
				harborComponent,
				"charts/harbor",
				harborComponent,
				config.Settings,
				true,
			)
		}

		return nil
	}

	var config rancherSettings

	err := metadata.PrimitiveDecode(table, &config)
	if err != nil {
		return fmt.Errorf("decode Rancher: %w", err)
	}

	if config.Enabled != nil && !*config.Enabled {
		return nil
	}

	s.appendNativeChart(rancherComponent, "charts/rancher", "cattle-system", config.Settings, true)
	if config.PublicEntry != nil {
		s.appendNativeChart(rancherPublicEntry, "deploy/platform/rancher/public-entry",
			"cattle-system", config.PublicEntry, false)
	}

	return nil
}

func (s *stack) appendNativeChart(
	name, chart, namespace string,
	settings map[string]any,
	skipHooks bool,
) {
	var component module
	component.Name = name
	component.Chart = chart
	component.Namespace = namespace
	component.ChartSettings = settings
	component.SkipHooks = skipHooks
	s.Modules = append(s.Modules, component)
}
