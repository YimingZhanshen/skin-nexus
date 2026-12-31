package plugin

import "context"

type InstallTxRecord struct {
	ID, Plugin, Kind, FromVersion, ToVersion, Source, State, Error string
	ActorUID                                                       int64
}

type InstallTxStore interface {
	CreateInstallTx(ctx context.Context, tx InstallTxRecord) error
	UpdateInstallTx(ctx context.Context, id, state, errText string) error
	InstallTxState(ctx context.Context, id string) (string, error)
}

func (m *Manager) installTxStore() InstallTxStore {
	if s, ok := m.platformStore().(InstallTxStore); ok {
		return s
	}
	return nil
}

// Managed installs already own a journal ID. Ordinary activations also
// need a unique durable decision, even for identical versions. Create the
// ledger row before BEGIN so a fresh locking read can wait on its UPDATE.
func (m *Manager) activationDecision(ctx context.Context, inst *instance, intent *swapIntent) (*swapIntent, error) {
	if intent != nil || m.platformStore() == nil {
		return intent, nil
	}
	origin := bundleOrigin{
		Name: inst.info.Name, Version: inst.info.Version, Source: inst.source,
		Trust: inst.trust, Signer: inst.signer, Checksum: inst.checksum,
	}
	if origin.Source == "" {
		origin.Source = "manual"
	}
	st := m.installTxStore()
	j := &swapIntent{ID: txID(), Incoming: origin, Tracked: st != nil, Marker: st == nil}
	if st == nil {
		return j, nil
	}
	err := st.CreateInstallTx(ctx, InstallTxRecord{
		ID: j.ID, Kind: "activate", Plugin: origin.Name, ToVersion: origin.Version,
		Source: origin.Source, State: "verifying", ActorUID: ActorFromContext(ctx),
	})
	return j, err
}

func (m *Manager) recordDecision(ctx context.Context, j *swapIntent, state string) error {
	if j != nil && j.Tracked {
		return m.installTxStore().UpdateInstallTx(ctx, j.ID, state, "")
	}
	if j != nil && j.Marker {
		return m.platformStore().SetOption(ctx, activationKey(j.Incoming.Name), j.ID)
	}
	return nil
}
