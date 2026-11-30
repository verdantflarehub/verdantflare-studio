package desktopconnection

import (
	"context"
	"crypto/x509"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

type MaintenanceConfig struct {
	Enabled                            bool
	CoreOrigin, CAFile, CredentialFile string
}

func loadMaintenanceConfig(getenv func(string) string) (MaintenanceConfig, error) {
	c := MaintenanceConfig{CoreOrigin: getenv("STUDIO_IDENTITY_MAINTENANCE_CORE_ORIGIN"), CAFile: getenv("STUDIO_IDENTITY_MAINTENANCE_CORE_CA_FILE"), CredentialFile: getenv("STUDIO_IDENTITY_MAINTENANCE_CORE_CREDENTIAL_FILE")}
	c.Enabled = c.CoreOrigin != "" || c.CAFile != "" || c.CredentialFile != ""
	if err := c.validate(); err != nil {
		return MaintenanceConfig{}, err
	}
	return c, nil
}
func (c MaintenanceConfig) validate() error {
	if !c.Enabled {
		if c.CoreOrigin != "" || c.CAFile != "" || c.CredentialFile != "" {
			return ErrInvalid
		}
		return nil
	}
	if !filepath.IsAbs(c.CAFile) || !filepath.IsAbs(c.CredentialFile) || c.CAFile == c.CredentialFile {
		return ErrInvalid
	}
	client, err := serviceidentity.NewClient(c.CoreOrigin, "core", x509.NewCertPool(), serviceidentity.FileCredentials(c.CredentialFile))
	if err != nil {
		return ErrInvalid
	}
	client.CloseIdleConnections()
	return nil
}
func maintenanceRoots(path string) (*x509.CertPool, error) {
	const maxCA = 256 << 10
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCA {
		return nil, ErrUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCA {
		return nil, ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxCA+1))
	roots := x509.NewCertPool()
	if err != nil || len(raw) > maxCA || !roots.AppendCertsFromPEM(raw) {
		return nil, ErrUnavailable
	}
	return roots, nil
}

type runtimeMaintenance struct {
	deliver func(context.Context) (bool, error)
	retain  func(context.Context, int) (int64, int64, error)
	core    *serviceidentity.Client
	logger  *slog.Logger
}

func newMaintenanceCore(c MaintenanceConfig) (*serviceidentity.Client, error) {
	if err := c.validate(); err != nil || !c.Enabled {
		return nil, ErrInvalid
	}
	roots, err := maintenanceRoots(c.CAFile)
	if err != nil {
		return nil, ErrUnavailable
	}
	source := serviceidentity.FileCredentials(c.CredentialFile)
	if _, _, err = source(); err != nil {
		return nil, ErrUnavailable
	}
	core, err := serviceidentity.NewClient(c.CoreOrigin, "core", roots, source)
	if err != nil {
		return nil, ErrUnavailable
	}
	return core, nil
}

func bindRuntimeMaintenance(store *Store, core *serviceidentity.Client) (*runtimeMaintenance, error) {
	if store == nil || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	dispatcher, err := NewRevocationDispatcher(store, core)
	if err != nil {
		return nil, ErrInvalid
	}
	return &runtimeMaintenance{dispatcher.DeliverNext, store.MaintainUploadRegistrations, core, slog.Default()}, nil
}
func (m *runtimeMaintenance) retention(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	expired, pruned, err := m.retain(ctx, 1000)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		m.logger.Info("desktop maintenance", "operation", "upload_retention", "outcome", "unavailable")
	} else if expired != 0 || pruned != 0 {
		m.logger.Info("desktop maintenance", "operation", "upload_retention", "outcome", "applied")
	}
}
func (m *runtimeMaintenance) run(ctx context.Context, deliveryInterval, retentionInterval time.Duration) {
	delivery := time.NewTicker(deliveryInterval)
	defer delivery.Stop()
	retention := time.NewTicker(retentionInterval)
	defer retention.Stop()
	m.retention(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-retention.C:
			m.retention(ctx)
		case <-delivery.C:
			if ctx.Err() != nil {
				return
			}
			selected, err := m.deliver(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.logger.Info("desktop maintenance", "operation", "revocation", "outcome", "unavailable")
			} else if selected {
				m.logger.Info("desktop maintenance", "operation", "revocation", "outcome", "applied")
			}
		}
	}
}

// StartMaintenance is explicit, one-shot and never starts a listener or runs
// migrations. Disabled configuration remains a no-op for old installations.
func (r *Runtime) StartMaintenance(ctx context.Context) error {
	if r == nil || ctx == nil || ctx.Err() != nil {
		return ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrInvalid
	}
	if r.maintenance == nil {
		return nil
	}
	if r.started {
		return ErrInvalid
	}
	r.started = true
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.done = make(chan struct{})
	go func() { defer close(r.done); r.maintenance.run(runCtx, time.Second, time.Hour) }()
	return nil
}
