package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/database"
)

var sourceTableName = regexp.MustCompile(`\A[A-Za-z0-9_]+\z`)

type tableManifest struct {
	Name       string `json:"name"`
	Rows       int64  `json:"rows"`
	SHA256     string `json:"sha256"`
	Definition string `json:"definition"`
}

type sourceManifest struct {
	Version int             `json:"version"`
	Tables  []tableManifest `json:"tables"`
}

func main() {
	directory := flag.String("snapshot", "", "directory containing the PHP snapshot manifest and table exports")
	core := flag.Bool("core", false, "also populate core tables in an empty rehearsal database")
	activity := flag.Bool("activity", false, "also populate member activity after the core import")
	history := flag.Bool("history", false, "also populate member history after the activity import")
	files := flag.String("files", "", "verified legacy upload directory to import after member history")
	uploads := flag.String("uploads", "", "target application uploads volume directory")
	key := flag.String("oidc-key", "", "private PHP signing key file for importing OAuth and payment data")
	config := flag.String("plugin-config", "", "exported PHP plugin settings JSON")
	flag.Parse()
	if *directory == "" || os.Getenv("DATABASE_URL") == "" {
		fmt.Fprintln(os.Stderr, "Set DATABASE_URL and pass -snapshot to import into the migration database.")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if (*files == "") != (*uploads == "") {
		fmt.Fprintln(os.Stderr, "Pass -files and -uploads together.")
		os.Exit(2)
	}
	if *key != "" && *files == "" {
		fmt.Fprintln(os.Stderr, "Pass -files and -uploads before importing OAuth and payment data.")
		os.Exit(2)
	}
	if *config != "" && *key == "" {
		fmt.Fprintln(os.Stderr, "Pass -oidc-key before importing site and plugin settings.")
		os.Exit(2)
	}
	if err := run(ctx, *directory, *core || *activity || *history || *files != "", *activity || *history || *files != "", *history || *files != "", *files, *uploads, *key, *config); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, directory string, core, activity, history bool, files, uploads, key, config string) error {
	manifestBytes, err := os.ReadFile(filepath.Join(directory, "manifest.json"))
	if err != nil {
		return err
	}
	var manifest sourceManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fmt.Errorf("invalid snapshot manifest: %w", err)
	}
	if err := validateManifest(manifest); err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("prepare target schema: %w", err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(manifestBytes))
	var total int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var imported string
		err := tx.QueryRow(ctx, `SELECT sha256 FROM php_legacy.snapshot WHERE singleton`).Scan(&imported)
		fresh := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !fresh {
			return err
		}
		if !fresh && imported != digest {
			return errors.New("the target archive contains a different PHP snapshot")
		}
		for _, table := range manifest.Tables {
			if fresh {
				if err := importTable(ctx, tx, directory, table); err != nil {
					return fmt.Errorf("archive %s: %w", table.Name, err)
				}
			}
			if err := verifyTable(ctx, tx, table); err != nil {
				return fmt.Errorf("verify %s: %w", table.Name, err)
			}
			total += table.Rows
		}
		if !fresh {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO php_legacy.snapshot (sha256) VALUES ($1)`, digest)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Printf("Verified %d source tables and %d rows in the target archive.\n", len(manifest.Tables), total)
	if core {
		if err := importCore(ctx, pool, digest); err != nil {
			return err
		}
	}
	if activity {
		if err := importActivity(ctx, pool); err != nil {
			return err
		}
	}
	if history {
		if err := importHistory(ctx, pool); err != nil {
			return err
		}
	}
	if files != "" {
		if err := importUploads(ctx, pool, files, uploads); err != nil {
			return err
		}
		if err := importSupplements(ctx, pool, files); err != nil {
			return err
		}
	}
	if key != "" {
		if err := importServiceAccounts(ctx, pool, key); err != nil {
			return err
		}
	}
	if config != "" {
		if err := importSettings(ctx, pool, config); err != nil {
			return err
		}
		return importCommunityPlugins(ctx, pool)
	}
	return nil
}

func validateManifest(manifest sourceManifest) error {
	if manifest.Version != 1 || len(manifest.Tables) == 0 {
		return errors.New("unknown or empty source manifest")
	}
	seen := make(map[string]bool, len(manifest.Tables))
	for _, table := range manifest.Tables {
		checksum, err := hex.DecodeString(table.SHA256)
		if err != nil || len(checksum) != sha256.Size || table.Rows < 0 || table.Definition == "" ||
			!sourceTableName.MatchString(table.Name) || seen[table.Name] {
			return errors.New("invalid source table metadata")
		}
		seen[table.Name] = true
	}
	return nil
}

func importTable(ctx context.Context, tx pgx.Tx, directory string, table tableManifest) error {
	file, err := os.Open(filepath.Join(directory, table.Name+".jsonl"))
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := tx.Exec(ctx, `INSERT INTO php_legacy.source_tables (name, row_count, sha256, definition)
		VALUES ($1, $2, $3, $4)`, table.Name, table.Rows, table.SHA256, table.Definition); err != nil {
		return err
	}
	hash := sha256.New()
	reader := bufio.NewReader(io.TeeReader(file, hash))
	var ordinal int64
	count, err := tx.CopyFrom(ctx, pgx.Identifier{"php_legacy", "source_rows"}, []string{"table_name", "row_number", "payload"},
		pgx.CopyFromFunc(func() ([]any, error) {
			line, err := reader.ReadBytes('\n')
			if errors.Is(err, io.EOF) && len(line) == 0 {
				return nil, nil
			}
			if err != nil {
				return nil, fmt.Errorf("read record %d: %w", ordinal+1, err)
			}
			if line[0] != '{' || !json.Valid(line) {
				return nil, fmt.Errorf("invalid JSON at record %d", ordinal+1)
			}
			ordinal++
			return []any{table.Name, ordinal, string(line[:len(line)-1])}, nil
		}))
	if err != nil {
		return err
	}
	if count != table.Rows || hex.EncodeToString(hash.Sum(nil)) != table.SHA256 {
		return errors.New("the table export does not match its manifest")
	}
	return nil
}

func verifyTable(ctx context.Context, tx pgx.Tx, table tableManifest) error {
	var count, recordedCount int64
	var digest, recordedDigest, definition string
	err := tx.QueryRow(ctx, `SELECT t.row_count, t.sha256, t.definition, count(r.row_number),
		encode(sha256(convert_to(COALESCE(string_agg(r.payload || chr(10), '' ORDER BY r.row_number), ''), 'UTF8')), 'hex')
		FROM php_legacy.source_tables t LEFT JOIN php_legacy.source_rows r ON t.name = r.table_name
		WHERE t.name = $1 GROUP BY t.name`, table.Name).Scan(&recordedCount, &recordedDigest, &definition, &count, &digest)
	if err != nil {
		return err
	}
	if count != table.Rows || recordedCount != table.Rows || digest != table.SHA256 || recordedDigest != table.SHA256 || definition != table.Definition {
		return errors.New("the target archive does not match its manifest")
	}
	return nil
}
