package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// Only persisted metadata can classify existing values as public. A disk
// declaration with the same name/version might already be a replacement.
type configDeclaration struct {
	Name, Version string
	Config        *ConfigSpec
}

// Only a hint to perform a separate pre-upgrade import. The activation
// itself always checks the locked row, even when the schemas look alike.
func needsConfigMigration(meta PluginMetaRecord, incoming *ConfigSpec) bool {
	if len(meta.Config) == 0 || bytes.Equal(meta.Config, []byte("{}")) {
		return false
	}
	var stored configDeclaration
	return incoming == nil || json.Unmarshal(meta.Manifest, &stored) != nil ||
		stored.Config == nil || !bytes.Equal(stored.Config.Schema, incoming.Schema)
}

func (m *Manager) migrateStoredConfig(ctx context.Context, name string, incoming *ConfigSpec, managed bool) error {
	return m.withConfigWrite(ctx, name, func(ctx context.Context, meta *PluginMetaRecord) error {
		if meta == nil {
			return nil
		}
		return m.flushStoredConfig(ctx, name, *meta, incoming, managed)
	})
}

// The SQL manifest classifies the public row on the next boot. Change
// only that declaration, preserving even unknown fields of the committed
// package. Never stamp a failed candidate's version, digest or permissions.
func repairManifest(meta PluginMetaRecord, schema json.RawMessage) ([]byte, error) {
	fields := make(map[string]json.RawMessage)
	if len(meta.Manifest) == 0 {
		// historicalConfig admitted only empty or entirely secret data.
		// Leave guard registrations unknown when there is no prior record.
		fields["name"], _ = json.Marshal(meta.Name)
		fields["version"], _ = json.Marshal(meta.Version)
	} else {
		var stored configDeclaration
		if err := json.Unmarshal(meta.Manifest, &stored); err != nil {
			return nil, err
		}
		if stored.Name != meta.Name || stored.Version != meta.Version {
			return nil, errors.New("plugin manifest identity mismatch; restore the original SQL manifest")
		}
		if stored.Config != nil && bytes.Equal(stored.Config.Schema, schema) {
			return meta.Manifest, nil
		}
		if err := json.Unmarshal(meta.Manifest, &fields); err != nil {
			return nil, err
		}
	}
	config, err := json.Marshal(ConfigSpec{Schema: schema})
	if err != nil {
		return nil, err
	}
	fields["config"] = config
	return json.Marshal(fields)
}

func (m *Manager) historicalConfig(name string, meta PluginMetaRecord, raw map[string]any) (*ConfigSpec, error) {
	var stored configDeclaration
	if len(meta.Manifest) != 0 {
		if err := json.Unmarshal(meta.Manifest, &stored); err != nil {
			return nil, err
		}
		if stored.Name == name && stored.Version == meta.Version && stored.Config != nil {
			return stored.Config, nil
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}
	missing := errors.New("cannot preserve plugin configuration without its previous schema; restore the original SQL manifest")
	if m.cfg.SecretBox == nil {
		return nil, errors.Join(missing, ErrPluginNoSecrets)
	}
	// Permit recovery of an entirely secret legacy object, even if its
	// entrypoint is missing. Never infer a public leaf from this hint.
	var hint configDeclaration
	if readManifest(filepath.Join(m.pluginDir(), name), &hint) == nil && hint.Name == name &&
		(meta.Version == "" || hint.Version == meta.Version) && hint.Config != nil {
		if schema, err := parseConfigSchema(hint.Config.Schema); err == nil && onlySecrets(schema.ByName, raw) {
			return hint.Config, nil
		}
	}
	return nil, missing
}

func onlySecrets(fields map[string]*ConfigField, raw map[string]any) bool {
	for key, value := range raw {
		f := fields[key]
		if f == nil {
			return false
		}
		if obj, ok := value.(map[string]any); ok {
			if f.Type != "object" || !onlySecrets(f.ByName, obj) {
				return false
			}
		} else if _, ok := value.(string); !ok || !f.Secret {
			return false
		}
	}
	return true
}

// Historical inspection needs property paths and sensitivity only. Do not
// validate old defaults, UI, constraints or types with the new package parser.
// This projection is never used to normalize values, build a form or run JS.
type historicalProperty struct {
	Type, Format string
	UI           string `json:"x-ui"`
	Items        json.RawMessage
	Default      json.RawMessage
	Properties   map[string]historicalProperty
}

func (p historicalProperty) sensitive() bool {
	return p.Format == "secret" || p.UI == "password"
}

type historicalSecrets struct {
	regular, ambiguous []secretField
}

func (h *historicalSecrets) inspect(group historicalProperty, parents []string, raw map[string]any, groupDefault bool) error {
	for key := range raw {
		if _, ok := group.Properties[key]; !ok {
			return errors.New("stored configuration has undeclared keys; restore the matching manifest")
		}
	}
	var siblings []string
	for _, name := range slices.Sorted(maps.Keys(group.Properties)) {
		p := group.Properties[name]
		if p.Type == "" {
			p.Type = "string"
			if len(p.Properties) != 0 {
				p.Type = "object"
			}
		}
		var item historicalProperty
		if p.Type == "array" && len(p.Items) != 0 {
			if err := json.Unmarshal(p.Items, &item); err != nil {
				return err
			}
		}
		if p.sensitive() || item.sensitive() {
			siblings = append(siblings, name)
		}
		obj, object := raw[name].(map[string]any)
		if raw[name] != nil && object != (p.Type == "object") {
			return errors.New("stored configuration does not match the historical object structure")
		}
		if p.Type == "object" {
			if err := h.inspect(p, append(parents, name), obj, groupDefault || len(p.Default) != 0 || p.sensitive()); err != nil {
				return err
			}
		}
	}
	for _, name := range siblings {
		p := group.Properties[name]
		f := secretAt(parents, name)
		conflict := slices.ContainsFunc(siblings, func(other string) bool {
			return other != name && strings.EqualFold(other, name)
		})
		if conflict || groupDefault || len(p.Default) != 0 || (p.Type != "" && p.Type != "string") ||
			(p.Type == "" && len(p.Properties) != 0) || (len(parents) == 0 && strings.HasPrefix(strings.ToLower(name), nestedPrefix)) {
			h.ambiguous = append(h.ambiguous, f)
		} else {
			h.regular = append(h.regular, f)
		}
	}
	return nil
}

func clearedLegacyValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// Check all ambiguous paths, including ciphertext-only values, before any
// write. Empty ancestors may remain after an operator removed the last leaf.
func (m *Manager) flushStoredConfig(ctx context.Context, name string, meta PluginMetaRecord, incoming *ConfigSpec, managed bool) error {
	raw, err := decodePublicConfig(meta.Config)
	if err != nil {
		return err
	}
	stored, err := m.historicalConfig(name, meta, raw)
	if err != nil || stored == nil {
		return err
	}
	if !managed && incoming != nil && bytes.Equal(stored.Schema, incoming.Schema) {
		return nil // strict incoming schema reads the complete SQL row
	}
	var root historicalProperty
	if err := json.Unmarshal(stored.Schema, &root); err != nil || root.Type != "object" {
		return errors.New("invalid historical plugin schema")
	}
	var old historicalSecrets
	if err := old.inspect(root, nil, raw, false); err != nil {
		return err
	}
	var retained map[string]bool
	if !managed && incoming != nil {
		next, err := parseConfigSchema(incoming.Schema)
		if err != nil {
			return err
		}
		retained = next.SecretFields()
	}
	changed := false
	for _, f := range old.ambiguous {
		_, _, _, sealed, err := m.platformStore().GetPluginSecret(ctx, name, f.key)
		if err != nil {
			return err
		}
		if sealed || !clearedLegacyValue(f.parent(raw, false)[f.name]) {
			return &ConfigError{Path: f.name, Message: "ambiguous legacy secret; rotate and remove affected values before upgrading (docs/deploy.md)"}
		}
		changed = f.removeEmptyPath(raw) || changed
	}
	for _, f := range old.regular {
		if retained[f.key] {
			continue
		}
		if _, exists := f.parent(raw, false)[f.name]; exists {
			// Leave live values in place for readSecrets below.
			changed = true
		} else {
			// A prior save can strip the last leaf but leave its group.
			changed = f.removeEmptyPath(raw) || changed
		}
	}
	if !changed {
		return nil
	}
	schema := &ConfigSchema{secrets: old.regular}
	legacy, err := m.readSecrets(ctx, name, schema, raw, true)
	if err != nil {
		return err
	}
	for _, f := range old.regular {
		f.removeEmptyPath(raw)
	}
	return m.writeConfig(ctx, name, schema, raw, legacy, nil)
}
