package web

import (
	"net/http"
	"net/url"
	"strconv"
)

const adminPHPMigrationPath = adminPath + "/php-migration"
const phpArchivePageSize = 50

// Only identifiers and operational fields approved for display are selected.
// Free text, credentials, claim codes, private messages and evidence stay in the archive.
var phpArchiveFields = map[string][]string{
	"bbs_ad_manager_ad":    {"id", "uid", "kind", "status", "start_time", "end_time", "version"},
	"bbs_ad_manager_order": {"id", "ad_id", "uid", "amount", "status", "payment_method", "create_time"},
	"bbs_admin_log":        {"id", "uid", "action", "create_time"},
	"bbs_ai_agent_log":     {"id", "uid", "action_type", "target_id", "created_at"},
	"bbs_checkin_user":     {"uid", "cards_count", "total_days", "continuous_days", "total_reward"},
	"bbs_content_action":   {"id", "operator_uid", "topic_id", "target_type", "target_id", "from_status", "to_status", "create_time"},
	"bbs_content_reward":   {"id", "recipient_uid", "topic_id", "target_type", "target_id", "kind", "amount", "ledger_id", "revoked", "recovered"},
	"bbs_game_record":      {"id", "uid", "game_id", "result", "cost_amount", "reward_amount", "create_time"},
	"bbs_login_log":        {"id", "uid", "status", "is_admin", "create_time"},
}

type phpArchiveTable struct {
	Name    string
	Rows    int64
	CanRead bool
}

type phpMigrationView struct {
	Tables         []phpArchiveTable
	Table          string
	Fields         []string
	Rows           [][]string
	Previous, Next string
}

func (app *web) adminPHPMigration(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	archive := phpMigrationView{Table: r.URL.Query().Get("table")}
	var err error
	if archive.Table == "" {
		archive.Tables, err = app.phpArchiveTables(r)
	} else {
		archive.Fields = phpArchiveFields[archive.Table]
		if len(archive.Fields) == 0 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		var after int64
		if raw := r.URL.Query().Get("after"); raw != "" {
			after, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || after < 0 || after > (1<<63)-1-phpArchivePageSize {
				app.problem(w, r, http.StatusBadRequest)
				return
			}
		}
		err = app.readPHPArchive(r, &archive, after)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-php-migration", Title: "PHP 迁移归档", User: actor, AdminPage: true, NoIndex: true, PHPMigration: archive})
}

func (app *web) phpArchiveTables(r *http.Request) ([]phpArchiveTable, error) {
	rows, err := app.store.pool.Query(r.Context(), `SELECT name, row_count FROM php_legacy.source_tables ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []phpArchiveTable
	for rows.Next() {
		var table phpArchiveTable
		if err := rows.Scan(&table.Name, &table.Rows); err != nil {
			return nil, err
		}
		table.CanRead = len(phpArchiveFields[table.Name]) != 0
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func (app *web) readPHPArchive(r *http.Request, archive *phpMigrationView, after int64) error {
	rows, err := app.store.pool.Query(r.Context(), `SELECT ARRAY(SELECT COALESCE(payload::jsonb->>field, '') FROM unnest($3::text[]) AS field)
		FROM php_legacy.source_rows WHERE table_name = $1 AND row_number > $2 ORDER BY row_number LIMIT $4`,
		archive.Table, after, archive.Fields, phpArchivePageSize+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	page := func(offset int64) string {
		params := url.Values{"table": {archive.Table}, "after": {strconv.FormatInt(offset, 10)}}
		return adminPHPMigrationPath + "?" + params.Encode()
	}
	if after > 0 {
		archive.Previous = page(max(0, after-phpArchivePageSize))
	}
	for rows.Next() {
		if len(archive.Rows) == phpArchivePageSize {
			archive.Next = page(after + phpArchivePageSize)
			break
		}
		var record []string
		if err := rows.Scan(&record); err != nil {
			return err
		}
		archive.Rows = append(archive.Rows, record)
	}
	return rows.Err()
}
