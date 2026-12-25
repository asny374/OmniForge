package app

import (
	_ "embed"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
)

//go:embed xiaomi-fastboot.yaml
var builtinSchemeYAML []byte

//go:embed single-partition.yaml
var builtinSinglePartitionYAML []byte

const builtinSchemePath = "schemes/xiaomi-fastboot.yaml"

type schemeFile struct {
	SchemaVersion int                     `yaml:"schema_version"`
	Overrides     settings.LayerOverrides `yaml:"overrides"`
}

func builtinSchemeDefinitions() []scheme.BuiltinDefinition {
	return []scheme.BuiltinDefinition{
		{
			ID:       "builtin-xiaomi-fastboot",
			FileName: "xiaomi-fastboot.yaml",
			RawYAML:  builtinSchemeYAML,
		},
		{
			ID:       "builtin-single-partition",
			FileName: "single-partition.yaml",
			RawYAML:  builtinSinglePartitionYAML,
		},
	}
}

func installBuiltinScheme(dataRoot string) error {
	root, err := os.OpenRoot(dataRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir("schemes", 0755); err != nil && !os.IsExist(err) {
		return err
	}
	for _, b := range builtinSchemeDefinitions() {
		rel := "schemes/" + b.FileName
		file, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := file.Write(b.RawYAML)
		closeErr := file.Close()
		if writeErr != nil {
			_ = root.Remove(rel)
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func readBuiltinScheme(dataRoot string) settings.LayerOverrides {
	raw, err := os.ReadFile(filepath.Join(dataRoot, builtinSchemePath))
	var doc schemeFile
	if err == nil && yaml.Unmarshal(raw, &doc) == nil && doc.SchemaVersion == 1 && doc.Overrides.LayerName != "" {
		return doc.Overrides
	}
	doc = schemeFile{}
	_ = yaml.Unmarshal(builtinSchemeYAML, &doc)
	return doc.Overrides
}
