package plugins

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrVersionConflict = errors.New("该插件版本已导入，且 ZIP 内容不同。请更新版本号后重新上传。")

type Store struct {
	pool *pgxpool.Pool
	dir  string
}

func NewStore(pool *pgxpool.Pool, dir string) *Store {
	if dir == "" {
		dir = filepath.Join("data", "plugins")
	}
	return &Store{pool: pool, dir: dir}
}

type Version struct {
	Manifest   Manifest
	ImportedAt time.Time
}

func (store *Store) List(ctx context.Context) ([]Version, error) {
	rows, err := store.pool.Query(ctx, `SELECT manifest, imported_at FROM forum_plugin_versions
		ORDER BY lower(manifest->>'name'), id, imported_at DESC, version DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Version])
}

func (store *Store) Import(ctx context.Context, bundle *Bundle, actorID int64) (bool, error) {
	m := bundle.manifest
	var imported bool
	err := pgx.BeginFunc(ctx, store.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `INSERT INTO forum_plugin_versions (id, version, manifest, bundle_hash, imported_by)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT (id, version) DO NOTHING`, m.ID, m.Version, m, bundle.hash, actorID)
		if err != nil {
			return err
		}
		imported = result.RowsAffected() == 1
		if !imported {
			var hash string
			err := tx.QueryRow(ctx, `SELECT bundle_hash FROM forum_plugin_versions
				WHERE id = $1 AND version = $2 FOR UPDATE`, m.ID, m.Version).Scan(&hash)
			if err != nil {
				return err
			}
			if hash != bundle.hash {
				return ErrVersionConflict
			}
		}
		if err := store.saveArchive(bundle); err != nil {
			return fmt.Errorf("save plugin %s %s: %w", m.ID, m.Version, err)
		}
		if !imported {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, forum_plugin_id, forum_plugin_version)
			VALUES ('forum_plugin_imported', 0, 0, 0, $1, $2, $3)`, actorID, m.ID, m.Version)
		return err
	})
	return imported && err == nil, err
}
