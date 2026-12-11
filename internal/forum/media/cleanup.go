package media

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RunCleanup removes files detached by committed content purges.
func RunCleanup(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		for range 100 {
			itemCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			found, err := cleanupUpload(itemCtx, pool)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "clean up purged upload", "error", err)
			}
			if !found || err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func cleanupUpload(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var found bool
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var directory, key string
		err := tx.QueryRow(ctx, `SELECT directory, key FROM uploads WHERE delete_after <= statement_timestamp()
			ORDER BY delete_after, key LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&directory, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if err := RemoveUploadFile(directory, key); err != nil {
			slog.WarnContext(ctx, "remove purged upload file", "key", key, "error", err)
			_, err = tx.Exec(ctx, `UPDATE uploads SET delete_after = statement_timestamp() + interval '1 minute' WHERE key = $1`, key)
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM uploads WHERE key = $1`, key)
		return err
	})
	return found, err
}

func RemoveUploadFile(directory, key string) error {
	if !ValidUploadDirectory(directory) || !ValidUploadKey(key) {
		return errors.New("invalid stored upload path")
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Join(directory, key)
	info, err := root.Lstat(name)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("upload is not a regular file")
		}
		err = root.Remove(name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
