package plugin

import (
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"
)

// This is host-owned metadata, never accepted from plugin.json. A non-nil
// empty set means registration completed without any fail-closed guards.
// Older hosts persisted permissions but not the outcomes of JS registration.
type storedManifest struct {
	Manifest
	GuardPolicies map[string]bool `json:"guardPolicies"`
	TreeSHA       string          `json:"treeSHA,omitempty"`
}

// Unrelated malformed fields (e.g. routes) must not hide declarations.
type guardDeclaration struct {
	Name          string          `json:"name"`
	Permissions   []string        `json:"permissions"`
	GuardPolicies map[string]bool `json:"guardPolicies"`
}

func (m *Manager) currentPolicies(name string) map[string]bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if inst := m.instances[name]; inst != nil {
		return inst.guardPolicies
	}
	return nil
}

// Nil means unknown. An empty map is a positive assertion that there were
// no fail-closed registrations. Only the host's SQL snapshot can assert it.
func committedPolicies(name string, raw []byte) map[string]bool {
	var stored guardDeclaration
	if json.Unmarshal(raw, &stored) != nil || stored.Name != name {
		return nil
	}
	if stored.GuardPolicies != nil {
		return stored.GuardPolicies
	}
	if slices.Contains(stored.Permissions, PermAuthGuards) {
		return maps.Clone(knownGuards)
	}
	if stored.Permissions != nil {
		return map[string]bool{}
	}
	return nil
}

// Called under beginChange. Preserve the last good inventory/metadata read
// across independent failures in reconciliation. Never consult candidate JS
// or accept an allow override from a damaged directory or an older rollback.
func (m *Manager) publishFailure(name string, err error, enabled bool) {
	next := failedInstance(name, err)
	next.guardPolicies = m.failurePolicies(name, nil, enabled, errors.Is(err, errSwapUncertain))
	m.replaceInstance(name, next)
}

func (m *Manager) failurePolicies(name string, stored map[string]bool, enabled, uncertain bool) map[string]bool {
	if !nameRe.MatchString(name) {
		return nil
	}
	ctx, cancel := m.workContext(m.ctx, 5*time.Second)
	defer cancel()
	current := m.currentPolicies(name)
	m.mu.RLock()
	deciding := m.deciding[name] != nil
	m.mu.RUnlock()
	if deciding || uncertain && enabled {
		return maps.Clone(knownGuards)
	}
	if !enabled && current == nil {
		on, err := m.readEnabledOption(ctx, name)
		if err != nil {
			slog.Warn("plugin: cannot confirm guard enablement", "plugin", name, "error", err)
		} else if !on {
			return nil
		}
	}

	if st := m.platformStore(); st != nil && stored == nil {
		meta, ok, err := st.GetPluginMeta(ctx, name)
		if err != nil {
			slog.Warn("plugin: cannot read guard metadata", "plugin", name, "error", err)
		} else if ok {
			if latest := committedPolicies(name, meta.Manifest); latest != nil {
				stored = latest
			}
		}
	}
	if stored == nil && current == nil {
		slog.Warn("plugin: guard registrations unavailable, denying all guard kinds", "plugin", name)
		return maps.Clone(knownGuards)
	}

	// SQL may already name the new generation while a pending journal
	// still protects its predecessor. Only committed generations contribute.
	deny := make(map[string]bool)
	include := func(policy map[string]bool) {
		for kind, closed := range policy {
			if knownGuards[kind] && closed {
				deny[kind] = true
			}
		}
	}
	if stored != nil {
		include(stored)
	} else {
		include(current)
	}
	if j, err := m.pendingIntent(name); err == nil {
		include(current)
		include(j.PreviousGuards)
	}
	return deny
}
