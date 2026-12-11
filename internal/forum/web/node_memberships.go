package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	errNodeOwnerCannotLeave = errors.New("请先将节点交接给另一位成员，再退出。")
	errNodeOwnerCandidate   = errors.New("该用户名无法接任。请选择符合条件的会员。")
)

type nodeMembership struct {
	ID, Count              int64
	Joined, Owner, Blocked bool
	Bookmarked             bool
	Login                  string
	NotificationLevel      string
	CreatedAt              *time.Time
	NewTopics              int64
	OwnerUsername          string
	OwnerName              string
	OwnerAvatar            string
}

type joinedNode struct {
	ID                                int64
	Slug, Name, Description, Category string
	Public, Owner, Official           bool
}

type nodeMember struct {
	Username, Name string
	Owner          bool
}

type nodeMembershipView struct {
	Tab, Notice, Action, Username string
	Nodes                         []joinedNode
	Node                          joinedNode
	Members                       []nodeMember
	Errors                        map[string]string
	Logo                          nodeLogoForm
}

func (v nodeMembershipView) ProfileForm() nodeApplicationView {
	return nodeApplicationView{Form: nodeApplication{Name: v.Node.Name, Description: v.Node.Description}, Errors: v.Errors}
}

func lockNodeUser(ctx context.Context, tx pgx.Tx, id int64, allowSilenced bool) error {
	err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND account_closed_at IS NULL AND NOT is_bot
		AND (suspended_until > now()) IS NOT TRUE AND ($2 OR (silenced_until > now()) IS NOT TRUE) FOR SHARE`, id, allowSilenced).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errTrustPermission
	}
	return err
}

func (s store) nodeMembership(ctx context.Context, slug string, actorID int64, zone string) (nodeMembership, error) {
	var membership nodeMembership
	err := s.pool.QueryRow(ctx, `SELECT n.id, (SELECT count(*) FROM node_memberships WHERE node_id = n.id),
		m.user_id IS NOT NULL, COALESCE(m.is_owner, false),
		EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $2 AND node_id = n.id),
		EXISTS (SELECT 1 FROM node_bookmarks WHERE user_id = $2 AND node_id = n.id), n.created_at,
		(SELECT count(*) FROM topics t WHERE t.node_id = n.id AND NOT t.is_hidden AND t.deleted_at IS NULL
			AND t.created_at >= date_trunc('day', now(), $3)),
		COALESCE(u.username, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_key, ''),
		COALESCE(p.level, CASE
			WHEN m.user_id IS NOT NULL AND viewer.member_preferences #> '{notification_channels,node_new_topic,site}' = 'true'::jsonb THEN 'all'
			WHEN m.user_id IS NOT NULL AND viewer.member_preferences #> '{notification_channels,node_hot_topic,site}' = 'true'::jsonb THEN 'hot'
			ELSE 'off' END)
		FROM nodes n LEFT JOIN node_memberships m ON m.node_id = n.id AND m.user_id = $2
		LEFT JOIN node_notification_preferences p ON p.node_id = n.id AND p.user_id = $2
		LEFT JOIN users viewer ON viewer.id = m.user_id
		LEFT JOIN node_memberships owner ON owner.node_id = n.id AND owner.is_owner
		LEFT JOIN users u ON u.id = owner.user_id AND u.account_closed_at IS NULL
		WHERE n.slug = $1 AND n.is_public`, slug, actorID, zone).
		Scan(&membership.ID, &membership.Count, &membership.Joined, &membership.Owner, &membership.Blocked, &membership.Bookmarked,
			&membership.CreatedAt, &membership.NewTopics, &membership.OwnerUsername, &membership.OwnerName, &membership.OwnerAvatar,
			&membership.NotificationLevel)
	return membership, err
}

func (app *web) changeNodeMembership(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	if action != "join" && action != "leave" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	var slug string
	var public bool
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(ctx, tx, actor.ID, action == "leave"); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT slug, is_public FROM nodes WHERE id = $1 FOR UPDATE`, id).Scan(&slug, &public); err != nil {
			return err
		}
		var resultRows int64
		event := "node_member_joined"
		if action == "join" {
			var blocked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_node_blocks WHERE user_id = $1 AND node_id = $2)`, actor.ID, id).Scan(&blocked); err != nil {
				return err
			}
			if !public || blocked {
				return pgx.ErrNoRows
			}
			result, err := tx.Exec(ctx, `INSERT INTO node_memberships (node_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, actor.ID)
			if err != nil {
				return err
			}
			resultRows = result.RowsAffected()
		} else {
			event = "node_member_left"
			var owner bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_memberships WHERE node_id = $1 AND user_id = $2 AND is_owner)`, id, actor.ID).Scan(&owner); err != nil {
				return err
			}
			if owner {
				return errNodeOwnerCannotLeave
			}
			result, err := tx.Exec(ctx, `DELETE FROM node_memberships WHERE node_id = $1 AND user_id = $2`, id, actor.ID)
			if err != nil {
				return err
			}
			resultRows = result.RowsAffected()
		}
		if resultRows == 0 {
			return nil
		}
		return recordNodeMemberEvent(ctx, tx, event, id, actor.ID, actor.ID)
	})
	if errors.Is(err, errNodeOwnerCannotLeave) {
		seeOther(w, r, nodeDirectoryPath+"/manage/"+strconv.FormatInt(id, 10)+"?result=owner")
		return
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	destination := nodeMinePath
	if public && r.PostForm.Get("from") != "mine" {
		destination = currentSite(r).Links.NodePath(slug)
	}
	seeOther(w, r, destination)
}

func recordNodeMemberEvent(ctx context.Context, tx pgx.Tx, kind string, nodeID, memberID, actorID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_member_id)
		VALUES ($1, $2, 0, 0, $3, $4)`, kind, nodeID, actorID, memberID)
	return err
}

func assignNodeOwner(ctx context.Context, tx pgx.Tx, nodeID, memberID, actorID int64) error {
	var previous int64
	err := tx.QueryRow(ctx, `SELECT user_id FROM node_memberships WHERE node_id = $1 AND is_owner`, nodeID).Scan(&previous)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if previous == memberID {
		return nil
	}
	if previous != 0 {
		if _, err := tx.Exec(ctx, `UPDATE node_memberships SET is_owner = false WHERE node_id = $1 AND user_id = $2`, nodeID, previous); err != nil {
			return err
		}
		if err := recordNodeMemberEvent(ctx, tx, "node_owner_released", nodeID, previous, actorID); err != nil {
			return err
		}
	}
	if memberID == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO node_memberships (node_id, user_id, is_owner) VALUES ($1, $2, true)
		ON CONFLICT (node_id, user_id) DO UPDATE SET is_owner = true`, nodeID, memberID); err != nil {
		return err
	}
	return recordNodeMemberEvent(ctx, tx, "node_owner_assigned", nodeID, memberID, actorID)
}

const joinedNodeColumns = `n.id, n.slug, n.name, n.description, c.name, n.is_public, m.is_owner, n.is_official`

func (app *web) nodeManage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	admin := strings.HasPrefix(r.URL.Path, adminNodesPath+"/")
	page := view{Kind: "node-manage", Title: "管理节点", User: actor, AdminPage: admin}
	if admin {
		page.Title = "成员与负责人"
		page.AdminForumPath = adminNodesPath
	}
	data := &page.NodeMemberships
	data.Action = r.URL.Path
	data.Notice = r.URL.Query().Get("result")
	data.Errors = make(map[string]string)
	n := &data.Node
	var ownerID int64
	err := app.store.pool.QueryRow(ctx, `SELECT n.id, n.slug, n.name, n.description, c.name, n.is_public, n.is_official, COALESCE(m.user_id, 0), n.logo_png IS NOT NULL
		FROM nodes n JOIN node_categories c ON c.id = n.category_id
		LEFT JOIN node_memberships m ON m.node_id = n.id AND m.is_owner WHERE n.id = $1`, id).
		Scan(&n.ID, &n.Slug, &n.Name, &n.Description, &n.Category, &n.Public, &n.Official, &ownerID, &data.Logo.HasLogo)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	n.Owner = ownerID != 0
	if !admin && actor.IsAdmin && ownerID != actor.ID && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		seeOther(w, r, adminNodeEditPath(id))
		return
	}
	if !admin && (ownerID != actor.ID || actor.Silenced) {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	if !admin && data.Logo.HasLogo {
		data.Logo.Preview = nodeLogoPreview(n.ID, n.Public, false)
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = app.saveNodeManagement(w, r, actor, admin, data)
		if status == 0 {
			return
		}
	}
	pageNumber, ok := app.nodeListPage(w, r)
	if !ok {
		return
	}
	var total int64
	if err := app.store.pool.QueryRow(ctx, `SELECT count(*) FROM node_memberships WHERE node_id = $1`, id).Scan(&total); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if !app.setNodePagination(w, r, &page, pageNumber, total, data.Action, nil) {
		return
	}
	rows, err := app.store.pool.Query(ctx, `SELECT u.username, u.display_name, m.is_owner FROM node_memberships m JOIN users u ON u.id = m.user_id
		WHERE m.node_id = $1 ORDER BY m.is_owner DESC, m.joined_at, m.user_id LIMIT $2 OFFSET $3`, id, nodeListPageSize, (pageNumber-1)*nodeListPageSize)
	if err == nil {
		data.Members, err = pgx.CollectRows(rows, pgx.RowToStructByPos[nodeMember])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.renderNodeMemberPage(w, r, status, page)
}

func adminNodeEditPath(id int64) string {
	return adminNodesPath + "/" + strconv.FormatInt(id, 10) + "/edit"
}

func (m nodeMembership) ManagePath(actor sessionUser) string {
	if actor.IsAdmin {
		return adminNodeEditPath(m.ID)
	}
	if m.Owner && !actor.Silenced {
		return "/nodes/manage/" + strconv.FormatInt(m.ID, 10)
	}
	return ""
}

func (m nodeMembership) ReportPath() string {
	return "/nodes/report/" + strconv.FormatInt(m.ID, 10)
}

func (app *web) saveNodeManagement(w http.ResponseWriter, r *http.Request, actor sessionUser, admin bool, data *nodeMembershipView) int {
	if !parseSettingsImageForm(w, r, 8<<10, 1) {
		app.problem(w, r, http.StatusBadRequest)
		return 0
	}
	action := r.PostForm.Get("action")
	username := strings.TrimSpace(r.PostForm.Get("username"))
	data.Username = username
	var logo []byte
	switch action {
	case "profile":
		if admin {
			app.problem(w, r, http.StatusBadRequest)
			return 0
		}
		data.Node.Name, data.Node.Description = readNodeProfile(r, data.Errors)
		logo = data.Logo.read(r)
	case "transfer":
		if !usernamePattern.MatchString(username) {
			data.Errors["member"] = "请输入接任者的用户名。"
		}
	case "clear":
		if !admin {
			app.problem(w, r, http.StatusForbidden)
			return 0
		}
	default:
		app.problem(w, r, http.StatusBadRequest)
		return 0
	}
	if len(data.Errors) > 0 || data.Logo.Error != "" {
		return http.StatusUnprocessableEntity
	}
	err := app.store.updateNodeManagement(r.Context(), actor.ID, admin, data.Node, action, username, logo, data.Logo.Remove)
	if errors.Is(err, errNodeOwnerCandidate) {
		data.Errors["member"] = err.Error()
		return http.StatusUnprocessableEntity
	}
	if err != nil {
		app.contentError(w, r, err)
		return 0
	}
	if action == "transfer" && !admin {
		seeOther(w, r, nodeMinePath+"?result=transferred")
	} else {
		seeOther(w, r, data.Action+"?result=saved")
	}
	return 0
}

func (s store) updateNodeManagement(ctx context.Context, actorID int64, admin bool, node joinedNode, action, username string, logo []byte, removeLogo bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(ctx, tx, actorID, false); err != nil {
			return err
		}
		var candidate int64
		if action == "transfer" {
			err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, username).Scan(&candidate)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && candidate == actorID && !admin {
				return errNodeOwnerCandidate
			}
			if err != nil {
				return err
			}
			if err := lockNodeUser(ctx, tx, candidate, false); err != nil {
				if errors.Is(err, errTrustPermission) {
					return errNodeOwnerCandidate
				}
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM nodes WHERE id = $1 FOR UPDATE`, node.ID).Scan(&node.ID); err != nil {
			return err
		}
		if !admin {
			var owner, member bool
			if err := tx.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM node_memberships WHERE node_id = $1 AND user_id = $2 AND is_owner),
				EXISTS (SELECT 1 FROM node_memberships WHERE node_id = $1 AND user_id = $3)`, node.ID, actorID, candidate).
				Scan(&owner, &member); err != nil {
				return err
			}
			if !owner {
				return errTrustPermission
			}
			if action == "transfer" && !member {
				return errNodeOwnerCandidate
			}
		}
		if action == "profile" {
			if _, err := tx.Exec(ctx, `UPDATE nodes SET name = $2, description = $3,
				logo_png = CASE WHEN $4 THEN NULL ELSE COALESCE($5, logo_png) END WHERE id = $1`,
				node.ID, node.Name, node.Description, removeLogo, logo); err != nil {
				return err
			}
			return recordForumEvent(ctx, tx, "node_updated", node.ID, 0, 0, actorID)
		}
		return assignNodeOwner(ctx, tx, node.ID, candidate, actorID)
	})
}
