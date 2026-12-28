package chat

import (
	"context"

	"muster/internal/core"
)

// keepChannelAdmin refuses to take admin rights from, or remove, the only active admin of a private channel.
func keepChannelAdmin(ctx context.Context, tx *core.Tx, ch, user core.ID) error {
	var last, alone bool
	err := tx.QueryRow(ctx, `SELECT
		EXISTS(SELECT 1 FROM channel_members m JOIN channels c ON c.id=m.channel_id WHERE m.channel_id=$1 AND m.user_id=$2 AND m.role='admin' AND c.kind='private' AND c.archived_at IS NULL)
		AND NOT EXISTS(SELECT 1 FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=$1 AND m.user_id<>$2 AND m.role='admin' AND u.deactivated_at IS NULL),
		NOT EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id=$1 AND m.user_id<>$2)`, ch, user).Scan(&last, &alone)
	switch {
	case err != nil || !last:
		return err
	case alone:
		return core.Conflict("This is the only member of the private channel. Archive the channel instead.")
	}
	return core.Conflict("This is the only admin of the private channel. Make someone else an admin first.")
}

// leaveChannel is the caller leaving, by either route.
func leaveChannel(c *core.Ctx, x *core.ChannelAccess) error {
	ctx, app, u, ch := c.Context(), c.App, c.User, x.Channel
	switch {
	case ch.Direct():
		return core.BadRequest("You cannot leave a direct or group message. Close it to hide it from your sidebar.")
	case ch.Slug == "general" && !u.IsGuest:
		return core.BadRequest("Everyone in the team stays in General. Mute it if it is too busy.")
	case !x.Member:
		return c.NoContent()
	}
	err := lockedTx(ctx, app, func(tx *core.Tx) error {
		if err := keepChannelAdmin(ctx, tx, ch.ID, u.ID); err != nil {
			return err
		}
		return tx.RemoveChannelMember(ctx, ch.ID, u.ID)
	})
	if err != nil {
		return err
	}
	app.Audit(c, "channel.member_remove", "channel", ch.ID.String(), map[string]any{"userId": u.ID, "self": true}, "")
	system(ctx, app, u, ch.ID, "leave", "@"+u.Username+" left the channel.", map[string]any{"userId": u.ID})
	return c.NoContent()
}

// teamChannel is a readable channel whose membership can change.
func teamChannel(c *core.Ctx) (*core.ChannelAccess, error) {
	x, err := readChannel(c)
	if err == nil && x.Channel.Direct() {
		err = core.BadRequest("The people in a direct or group message are fixed. Start a new one with the people you want.")
	}
	return x, err
}

func registerChannelMembers(app *core.App) {
	app.Handle("POST /api/v1/channels/{id}/join", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		ch := x.Channel
		if !x.Member {
			// Only public team channels are readable without membership, and never by guests.
			if ch.ArchivedAt != nil {
				return core.Conflict("This channel is archived and cannot be joined.")
			}
			if err := lockedTx(ctx, app, func(tx *core.Tx) error { return tx.AddChannelMember(ctx, ch.ID, u.ID, "member", "manual") }); err != nil {
				return err
			}
			system(ctx, app, u, ch.ID, "join", "@"+u.Username+" joined the channel.", map[string]any{"userId": u.ID})
			app.Audit(c, "channel.member_add", "channel", ch.ID.String(), map[string]any{"userId": u.ID, "self": true}, "")
		}
		return replyChannel(c, 200, ch.ID)
	})

	app.Handle("POST /api/v1/channels/{id}/leave", func(c *core.Ctx) error {
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		return leaveChannel(c, x)
	})

	app.Handle("GET /api/v1/channels/{id}/members", func(c *core.Ctx) error {
		x, err := readChannel(c)
		if err != nil {
			return err
		}
		p, err := memberPage(c, "channel_members", "channel_id", x.Channel.ID)
		if err != nil {
			return err
		}
		return c.OK(p)
	})

	// Public channels: any member who is not a guest may add people. Private channels and adding guests: admins.
	app.Handle("POST /api/v1/channels/{id}/members", func(c *core.Ctx) error {
		ctx, u := c.Context(), c.User
		x, err := teamChannel(c)
		if err != nil {
			return err
		}
		ch := x.Channel
		if !x.CanManage && (u.IsGuest || !x.Member || ch.Kind != "public") {
			return core.Forbidden("Only a channel or team admin can add people here.")
		}
		if ch.ArchivedAt != nil {
			return core.Conflict("This channel is archived. Unarchive it before adding people.")
		}
		var in struct{ UserIDs []core.ID }
		if err := c.Bind(&in); err != nil {
			return err
		}
		ids, err := userIDs(in.UserIDs)
		if err != nil {
			return err
		}
		if !x.CanManage {
			var guests bool
			if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=ANY($1) AND is_guest)`, ids).Scan(&guests); err != nil {
				return err
			}
			if guests {
				return core.Forbidden("Only a channel or team admin can add a guest.")
			}
		}
		var added []core.ID
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			added = nil
			for _, id := range ids {
				var member bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id=$1 AND user_id=$2)`, ch.ID, id).Scan(&member); err != nil {
					return err
				}
				if member {
					continue
				}
				if err := tx.AddChannelMember(ctx, ch.ID, id, "member", "manual"); err != nil {
					return err
				}
				added = append(added, id)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(added) > 0 {
			app.Audit(c, "channel.member_add", "channel", ch.ID.String(), map[string]any{"userIds": added}, "")
			system(ctx, app, u, ch.ID, "added", "@"+u.Username+" added "+usernames(ctx, app, added)+".", map[string]any{"userIds": added})
		}
		return c.NoContent()
	})

	app.Handle("PATCH /api/v1/channels/{id}/members/{userId}", func(c *core.Ctx) error {
		ctx := c.Context()
		x, err := teamChannel(c)
		if err != nil {
			return err
		}
		if !x.CanManage {
			return core.Forbidden("Only a channel or team admin can change roles.")
		}
		uid, err := c.ParamID("userId")
		if err != nil {
			return err
		}
		role, err := roleBody(c)
		if err != nil {
			return err
		}
		ch := x.Channel.ID
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			var old string
			var guest bool
			err := tx.QueryRow(ctx, `SELECT m.role,u.is_guest FROM channel_members m JOIN users u ON u.id=m.user_id WHERE m.channel_id=$1 AND m.user_id=$2`, ch, uid).Scan(&old, &guest)
			if core.IsNoRows(err) {
				return core.NotFound("That channel member")
			}
			if err != nil || old == role {
				return err
			}
			if guest && role == "admin" {
				return core.BadRequest("A guest cannot be a channel admin.")
			}
			if role != "admin" {
				if err := keepChannelAdmin(ctx, tx, ch, uid); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE channel_members SET role=$3 WHERE channel_id=$1 AND user_id=$2`, ch, uid, role); err != nil {
				return err
			}
			return tx.Emit(ctx, core.ToUser(uid), "membership.changed", map[string]any{"channelId": ch, "joined": true})
		})
		if err != nil {
			return err
		}
		app.Audit(c, "channel.member_role", "channel", ch.String(), map[string]any{"userId": uid, "role": role}, "")
		return c.NoContent()
	})

	app.Handle("DELETE /api/v1/channels/{id}/members/{userId}", func(c *core.Ctx) error {
		ctx := c.Context()
		x, err := teamChannel(c)
		if err != nil {
			return err
		}
		uid, err := c.ParamID("userId")
		if err != nil {
			return err
		}
		if uid == c.User.ID {
			return leaveChannel(c, x)
		}
		if !x.CanManage {
			return core.Forbidden("Only a channel or team admin can remove people.")
		}
		ch := x.Channel
		err = lockedTx(ctx, app, func(tx *core.Tx) error {
			var member, guest bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id=$1 AND user_id=u.id), u.is_guest FROM users u WHERE u.id=$2`, ch.ID, uid).Scan(&member, &guest); err != nil && !core.IsNoRows(err) {
				return err
			}
			if !member {
				return core.NotFound("That channel member")
			}
			if ch.Slug == "general" && !guest {
				return core.BadRequest("Everyone in the team stays in General. Remove them from the team instead.")
			}
			if err := keepChannelAdmin(ctx, tx, ch.ID, uid); err != nil {
				return err
			}
			return tx.RemoveChannelMember(ctx, ch.ID, uid)
		})
		if err != nil {
			return err
		}
		app.Audit(c, "channel.member_remove", "channel", ch.ID.String(), map[string]any{"userId": uid}, "")
		system(ctx, app, c.User, ch.ID, "removed", "@"+c.User.Username+" removed "+usernames(ctx, app, []core.ID{uid})+".", map[string]any{"userId": uid})
		return c.NoContent()
	})
}
