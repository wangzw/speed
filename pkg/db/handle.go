package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/config"
)

type database struct {
	spec        Spec
	cfg         lockingConfig
	handle      *gorm.DB
	logger      *slog.Logger
	plugins     []pluginInstall
	digest      func(plaintext string) string
	release     func() error
	releaseOnce sync.Once
	releaseErr  error
}

var _ Database = (*database)(nil)

func (s Spec) newDatabase(ctx context.Context, reader config.Reader, plugins []pluginInstall,
	logger *slog.Logger,
) (*database, error) {
	cfg, err := s.read(reader)
	if err != nil {
		return nil, err
	}
	release, err := s.acquireExclusive(cfg)
	if err != nil {
		return nil, err
	}
	handle, err := openHandle(ctx, s, cfg, logger)
	if err != nil {
		return nil, errors.Join(err, runRelease(release))
	}
	digest, err := digestFor(s.ConfigNamespace, cfg.Config)
	if err != nil {
		return nil, errors.Join(err, Close(handle), runRelease(release))
	}
	// Before the product exists, so no caller can issue a statement the
	// declared plugins were meant to reach without them.
	if err := installPlugins(handle, plugins); err != nil {
		return nil, errors.Join(err, Close(handle), runRelease(release))
	}
	return &database{
		spec:    s,
		cfg:     cfg,
		handle:  handle,
		logger:  logger,
		plugins: plugins,
		digest:  digest,
		release: release,
	}, nil
}

func (s Spec) acquireExclusive(cfg lockingConfig) (func() error, error) {
	if s.Exclusive == nil || !cfg.Exclusive {
		return nil, nil
	}
	release, err := s.Exclusive(strings.TrimSpace(cfg.DSN))
	if err != nil {
		return nil, fmt.Errorf("%s: taking the process-exclusive lock on its database file: %w",
			s.ModuleName, err)
	}
	return release, nil
}

func runRelease(release func() error) error {
	if release == nil {
		return nil
	}
	return release()
}

func (d *database) releaseExclusive() error {
	if d == nil || d.release == nil {
		return nil
	}
	d.releaseOnce.Do(func() { d.releaseErr = d.release() })
	return d.releaseErr
}

func (d *database) DB() *gorm.DB { return d.handle }

func (d *database) Dialect() Dialect { return d.spec.Dialect }

func (d *database) BlindIndex(plaintext string) string {
	if d.digest == nil {
		panic("db: BlindIndex was called on a database assembled without the key " +
			"derivation it works under")
	}
	return d.digest(plaintext)
}

func (d *database) Open(ctx context.Context, dsn string) (*gorm.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("%w: Open was handed a blank %s locator, and a connection this module "+
			"builds has to name the database it reaches", ErrConnectFailed, d.spec.Dialect)
	}
	cfg := d.cfg
	cfg.DSN = dsn
	handle, err := openHandle(ctx, d.spec, cfg, d.logger)
	if err != nil {
		return nil, err
	}
	if err := markOpened(handle, d.handle); err != nil {
		return nil, errors.Join(err, Close(handle))
	}
	if err := installPlugins(handle, d.plugins); err != nil {
		return nil, errors.Join(err, Close(handle))
	}
	return handle, nil
}
