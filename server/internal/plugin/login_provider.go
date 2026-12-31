package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
)

// Provider call budgets (M5). Variables rather than constants so package tests
// can shorten them without waiting out the real limits.
var (
	providerAuthorizeTimeout = 5 * time.Second
	providerExchangeTimeout  = 10 * time.Second
)

var (
	// ErrProviderUnavailable means the plugin is disabled/unloaded or the
	// provider id is not registered on a live runtime.
	ErrProviderUnavailable = errors.New("plugin: login provider unavailable")
	// ErrProviderFailed means the provider ran but threw, timed out or returned
	// a value of the wrong shape.
	ErrProviderFailed = errors.New("plugin: login provider call failed")
)

type providerReg struct {
	id        string
	authorize goja.Callable
	exchange  goja.Callable
}

// ExternalProvider is one enabled, loaded and registered login provider.
type ExternalProvider struct {
	Plugin   string `json:"plugin"`
	Provider string `json:"provider"`
	Label    string `json:"label"`
}

// regLoginProvider handles skin.login.provider(id, {authorize, exchange}).
// It is load-time only: the id must be declared in plugin.json's login block.
func (rt *runtime) regLoginProvider(call goja.FunctionCall) goja.Value {
	if !rt.info.hasPermission(PermLoginProvider) {
		rt.loadErr = errors.New("missing permission \"login:provider\" for login.provider")
		return goja.Undefined()
	}
	id := strings.TrimSpace(call.Argument(0).String())
	declared := false
	if rt.info.Login != nil {
		for _, p := range rt.info.Login.Providers {
			if p.ID == id {
				declared = true
				break
			}
		}
	}
	if !declared {
		rt.loadErr = fmt.Errorf("login provider %q is not declared in plugin.json", id)
		return goja.Undefined()
	}
	raw := call.Argument(1)
	if raw == nil || goja.IsUndefined(raw) || goja.IsNull(raw) {
		rt.loadErr = fmt.Errorf("login provider %q: authorize and exchange functions are required", id)
		return goja.Undefined()
	}
	obj := raw.ToObject(rt.vm)
	if obj == nil {
		rt.loadErr = fmt.Errorf("login provider %q: authorize and exchange functions are required", id)
		return goja.Undefined()
	}
	authorize, ok := goja.AssertFunction(obj.Get("authorize"))
	if !ok {
		rt.loadErr = fmt.Errorf("login provider %q: authorize must be a function", id)
		return goja.Undefined()
	}
	exchange, ok := goja.AssertFunction(obj.Get("exchange"))
	if !ok {
		rt.loadErr = fmt.Errorf("login provider %q: exchange must be a function", id)
		return goja.Undefined()
	}
	if _, dup := rt.providers[id]; dup {
		rt.loadErr = fmt.Errorf("duplicate login provider %q", id)
		return goja.Undefined()
	}
	rt.providers[id] = providerReg{id: id, authorize: authorize, exchange: exchange}
	return goja.Undefined()
}

// provider looks up a registered provider on a live runtime.
func (rt *runtime) provider(id string) (providerReg, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.vm == nil {
		return providerReg{}, false
	}
	p, ok := rt.providers[id]
	return p, ok
}

func (rt *runtime) callProvider(ctx context.Context, id, phase string, timeout time.Duration, input map[string]any) (any, error) {
	rt.mu.Lock()
	vmClosed := rt.vm == nil
	rt.mu.Unlock()
	if vmClosed {
		return nil, ErrProviderUnavailable
	}
	p, ok := rt.provider(id)
	if !ok {
		return nil, ErrProviderUnavailable
	}
	fn := p.authorize
	if phase == "exchange" {
		fn = p.exchange
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The fork's withContextTimeout owns the VM admission window: it sets
	// rt.executionCtx to the call's deadline (visible to net/login bridges)
	// and never lets a goja.Value escape that window, so export here.
	var exported any
	var hasValue bool
	err := rt.withContextTimeout(callCtx, timeout, func() (goja.Value, error) {
		v, err := fn(goja.Undefined(), rt.vm.ToValue(input))
		if err != nil {
			return nil, err
		}
		if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			exported = v.Export()
			hasValue = true
		}
		return nil, nil
	})
	if err != nil {
		rt.record(err)
		if errors.Is(err, errRuntimeClosed) {
			return nil, ErrProviderUnavailable
		}
		if errors.Is(err, errTimeout) {
			return nil, fmt.Errorf("%w: %s timed out", ErrProviderFailed, phase)
		}
		return nil, fmt.Errorf("%w: %s: %v", ErrProviderFailed, phase, err)
	}
	if !hasValue {
		return nil, fmt.Errorf("%w: %s returned nothing", ErrProviderFailed, phase)
	}
	return exported, nil
}

func (rt *runtime) callProviderAuthorize(ctx context.Context, id string, input map[string]any) (string, error) {
	out, err := rt.callProvider(ctx, id, "authorize", providerAuthorizeTimeout, input)
	if err != nil {
		return "", err
	}
	s, ok := out.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%w: authorize must return a URL string", ErrProviderFailed)
	}
	return s, nil
}

func (rt *runtime) callProviderExchange(ctx context.Context, id string, input map[string]any) (map[string]any, error) {
	out, err := rt.callProvider(ctx, id, "exchange", providerExchangeTimeout, input)
	if err != nil {
		return nil, err
	}
	m, ok := out.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: exchange must return an object", ErrProviderFailed)
	}
	return m, nil
}

// ExternalProviders lists registered providers from enabled, loaded plugins.
// Disabled plugins are hidden here while their bindings stay in the database.
func (m *Manager) ExternalProviders() []ExternalProvider {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ExternalProvider, 0)
	for _, name := range m.order {
		inst := m.instances[name]
		if inst == nil || !inst.enabled || inst.rt == nil || inst.info.Login == nil {
			continue
		}
		for _, spec := range inst.info.Login.Providers {
			if _, ok := inst.rt.providers[spec.ID]; ok {
				out = append(out, ExternalProvider{Plugin: name, Provider: spec.ID, Label: spec.Label})
			}
		}
	}
	return out
}

func (m *Manager) providerRuntime(pluginName, providerID string) (*runtime, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst := m.instances[pluginName]
	if inst == nil || !inst.enabled || inst.rt == nil || inst.info.Login == nil {
		return nil, ErrProviderUnavailable
	}
	for _, spec := range inst.info.Login.Providers {
		if spec.ID == providerID {
			if _, ok := inst.rt.providers[providerID]; ok {
				return inst.rt, nil
			}
		}
	}
	return nil, ErrProviderUnavailable
}

// CallExternalAuthorize asks providerID of pluginName to build the authorize
// URL. input carries {state, codeChallenge, codeChallengeMethod, redirectUri,
// intent}. Budget: providerAuthorizeTimeout (5s).
func (m *Manager) CallExternalAuthorize(ctx context.Context, pluginName, providerID string, input map[string]any) (string, error) {
	rt, err := m.providerRuntime(pluginName, providerID)
	if err != nil {
		return "", err
	}
	return rt.callProviderAuthorize(ctx, providerID, input)
}

// CallExternalExchange asks providerID of pluginName to turn the callback code
// into an identity map. input carries {code, state, redirectUri, codeVerifier}.
// Budget: providerExchangeTimeout (10s).
func (m *Manager) CallExternalExchange(ctx context.Context, pluginName, providerID string, input map[string]any) (map[string]any, error) {
	rt, err := m.providerRuntime(pluginName, providerID)
	if err != nil {
		return nil, err
	}
	return rt.callProviderExchange(ctx, providerID, input)
}
